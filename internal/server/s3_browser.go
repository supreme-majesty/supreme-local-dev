package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/go-connections/nat"
	"github.com/supreme-majesty/supreme-local-dev/internal/docker"
	"github.com/supreme-majesty/supreme-local-dev/internal/orchestrate"
	"github.com/supreme-majesty/supreme-local-dev/internal/reconcile"
)

const (
	maxS3UploadBytes  = 25 << 20 // 25 MiB per upload
	maxS3PreviewBytes = 256 << 10
	s3DefaultRegion   = "us-east-1"
)

var s3BucketNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// S3Instance describes a discovered MinIO / S3-compatible container.
type S3Instance struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Project    string `json:"project,omitempty"`
	State      string `json:"state"`
	Shared     bool   `json:"shared,omitempty"`
	Endpoint   string `json:"endpoint"`
	Access     string `json:"access_key"`
	DefaultSec bool   `json:"default_secret,omitempty"`
	secret     string
}

type S3Bucket struct {
	Name         string `json:"name"`
	CreationDate string `json:"creation_date,omitempty"`
}

type S3Object struct {
	Key          string `json:"key"`
	Size         int64  `json:"size"`
	LastModified string `json:"last_modified,omitempty"`
	ETag         string `json:"etag,omitempty"`
}

func (s *Server) registerS3Browser(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/storage/instances", s.handleS3Instances)
	mux.HandleFunc("GET /api/v2/storage/buckets", s.handleS3ListBuckets)
	mux.HandleFunc("POST /api/v2/storage/buckets", s.handleS3CreateBucket)
	mux.HandleFunc("DELETE /api/v2/storage/buckets/{bucket}", s.handleS3DeleteBucket)
	mux.HandleFunc("GET /api/v2/storage/objects", s.handleS3ListObjects)
	mux.HandleFunc("POST /api/v2/storage/objects", s.handleS3UploadObject)
	mux.HandleFunc("GET /api/v2/storage/object", s.handleS3GetObject)
	mux.HandleFunc("DELETE /api/v2/storage/object", s.handleS3DeleteObject)
}

func isMinIOImage(image string) bool {
	name := strings.ToLower(image)
	if i := strings.LastIndex(name, "@"); i >= 0 {
		name = name[:i]
	}
	base := path.Base(name)
	if i := strings.Index(base, ":"); i >= 0 {
		base = base[:i]
	}
	return base == "minio" || strings.HasPrefix(base, "minio-")
}

func (s *Server) discoverS3Instances(ctx context.Context) ([]S3Instance, error) {
	if s.s3EndpointURL != "" {
		return []S3Instance{{
			ID:       "sld-plugin-minio",
			Label:    "Shared MinIO (sld-plugin-minio)",
			State:    "running",
			Shared:   true,
			Endpoint: strings.TrimRight(s.s3EndpointURL, "/"),
			Access:   "sld",
			secret:   "sld-secret",
		}}, nil
	}

	all, err := s.opts.Engine.ListAllContainers(ctx)
	if err != nil {
		return nil, err
	}
	projNames := map[string]string{}
	if results, err := s.scan(false); err == nil {
		for _, r := range results {
			if id, err := s.opts.Env.ProjectIdentity(r.Root); err == nil && id != nil {
				projNames[id.ID] = r.Name
			}
		}
	}

	var out []S3Instance
	for _, c := range all {
		isShared := c.Labels[pluginLabel] == "minio" || c.Name == "sld-plugin-minio"
		if !isShared && !isMinIOImage(c.Image) {
			continue
		}
		var cfgEnv []string
		var info types.ContainerJSON
		if inspected, err := s.opts.Engine.InspectContainer(ctx, c.ID); err == nil {
			info = inspected
			if inspected.Config != nil {
				cfgEnv = inspected.Config.Env
			}
		}
		access := envValue(cfgEnv, "MINIO_ROOT_USER", "MINIO_ACCESS_KEY")
		if access == "" {
			access = "sld"
		}
		secret := envValue(cfgEnv, "MINIO_ROOT_PASSWORD", "MINIO_SECRET_KEY")
		if secret == "" {
			secret = "sld-secret"
		}
		endpoint := s.s3EndpointForContainer(ctx, c, info, isShared)
		pid := c.Labels[docker.LabelProject]
		proj := projNames[pid]
		label := c.Name
		if isShared {
			label = "Shared MinIO (" + c.Name + ")"
		} else if proj != "" {
			label = proj + " (" + c.Name + ")"
		}
		out = append(out, S3Instance{
			ID:         c.Name,
			Label:      label,
			Project:    proj,
			State:      c.State,
			Shared:     isShared,
			Endpoint:   endpoint,
			Access:     access,
			DefaultSec: isShared && secret == "sld-secret",
			secret:     secret,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *Server) s3EndpointForContainer(ctx context.Context, c *reconcile.ActualContainer, info types.ContainerJSON, isShared bool) string {
	if s.opts.Env != nil && s.opts.Env.InContainer() {
		if isShared && s.opts.Env.ContainerID() != "" {
			_ = s.opts.Engine.ConnectNetwork(ctx, orchestrate.GlobalNetwork, s.opts.Env.ContainerID())
		}
		return fmt.Sprintf("http://%s:9000", c.Name)
	}
	if info.NetworkSettings != nil {
		if bindings, ok := info.NetworkSettings.Ports[nat.Port("9000/tcp")]; ok && len(bindings) > 0 && bindings[0].HostPort != "" {
			host := bindings[0].HostIP
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			return fmt.Sprintf("http://%s:%s", host, bindings[0].HostPort)
		}
	}
	return "http://127.0.0.1:9000"
}

func (s *Server) resolveS3Instance(ctx context.Context, requested string) (*S3Instance, error) {
	instances, err := s.discoverS3Instances(ctx)
	if err != nil {
		return nil, err
	}
	if len(instances) == 0 {
		return nil, errors.New("no MinIO / S3 container found — enable the MinIO plugin first")
	}
	if requested == "" {
		for i := range instances {
			if instances[i].State == "running" {
				return &instances[i], nil
			}
		}
		return nil, fmt.Errorf("%s is %s; start the MinIO plugin first", instances[0].ID, instances[0].State)
	}
	for i := range instances {
		if instances[i].ID == requested {
			if instances[i].State != "running" {
				return nil, fmt.Errorf("%s is %s; start it first", instances[i].ID, instances[i].State)
			}
			return &instances[i], nil
		}
	}
	return nil, fmt.Errorf("storage instance %q not found", requested)
}

// --- Pure-Go AWS SigV4 S3 Signer ---

func s3EncodePathSegment(seg string) string {
	// RFC 3986 unreserved: A-Z a-z 0-9 - _ . ~
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func s3CanonicalURI(rawPath string) string {
	if rawPath == "" || rawPath == "/" {
		return "/"
	}
	parts := strings.Split(rawPath, "/")
	for i, p := range parts {
		parts[i] = s3EncodePathSegment(p)
	}
	res := strings.Join(parts, "/")
	if !strings.HasPrefix(res, "/") {
		res = "/" + res
	}
	return res
}

func s3CanonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	type kv struct{ k, v string }
	var pairs []kv
	for k, vals := range q {
		ek := s3EncodePathSegment(k)
		if len(vals) == 0 {
			pairs = append(pairs, kv{ek, ""})
			continue
		}
		for _, v := range vals {
			pairs = append(pairs, kv{ek, s3EncodePathSegment(v)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = p.k + "=" + p.v
	}
	return strings.Join(parts, "&")
}

func hmacSHA256Bytes(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func signS3Request(req *http.Request, payload []byte, accessKey, secretKey, region string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadSum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(payloadSum[:])

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	canonicalURI := s3CanonicalURI(req.URL.Path)
	canonicalQuery := s3CanonicalQuery(req.URL.Query())
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	crSum := sha256.Sum256([]byte(canonicalRequest))
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crSum[:]),
	}, "\n")

	kDate := hmacSHA256Bytes([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, region)
	kService := hmacSHA256Bytes(kRegion, "s3")
	kSigning := hmacSHA256Bytes(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256Bytes(kSigning, stringToSign))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", auth)
}

func (s *Server) doS3(ctx context.Context, inst *S3Instance, method, objPath string, query url.Values, body []byte, contentType string) (*http.Response, error) {
	u, err := url.Parse(inst.Endpoint)
	if err != nil {
		return nil, err
	}
	canonicalURI := s3CanonicalURI(objPath)
	rawQuery := s3CanonicalQuery(query)
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.Scheme+"://"+u.Host+"/", reader)
	if err != nil {
		return nil, err
	}
	// Assign Path, RawPath, and RawQuery directly so Go's HTTP transport sends
	// the exact RFC 3986 path and query string that SigV4 signs (including spaces,
	// '+', parentheses, etc.).
	req.URL.Path = objPath
	req.URL.RawPath = canonicalURI
	req.URL.RawQuery = rawQuery
	req.ContentLength = int64(len(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	signS3Request(req, body, inst.Access, inst.secret, s3DefaultRegion, time.Now())
	client := &http.Client{Timeout: 30 * time.Second}
	return client.Do(req)
}

type s3ErrorXML struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func parseS3Error(resp *http.Response) string {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	var e s3ErrorXML
	if xml.Unmarshal(raw, &e) == nil && (e.Message != "" || e.Code != "") {
		if e.Message != "" {
			return fmt.Sprintf("%s (%s)", e.Message, e.Code)
		}
		return e.Code
	}
	return fmt.Sprintf("S3 returned HTTP %d", resp.StatusCode)
}

func validateS3Bucket(name string) error {
	if !s3BucketNameRe.MatchString(name) || strings.Contains(name, "..") {
		return errors.New("bucket name must be 3-63 lowercase letters, digits, hyphens, or dots")
	}
	return nil
}

func validateS3Key(key string) error {
	if key == "" || strings.ContainsRune(key, '\x00') {
		return errors.New("valid object key is required")
	}
	for _, seg := range strings.Split(strings.ReplaceAll(key, "\\", "/"), "/") {
		if seg == ".." {
			return errors.New("object key must not contain '..' path traversal segments")
		}
	}
	return nil
}

// --- HTTP Handlers ---

func (s *Server) handleS3Instances(w http.ResponseWriter, r *http.Request) {
	instances, err := s.discoverS3Instances(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if instances == nil {
		instances = []S3Instance{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": instances})
}

type listBucketsXML struct {
	Buckets []struct {
		Name         string `xml:"Name"`
		CreationDate string `xml:"CreationDate"`
	} `xml:"Buckets>Bucket"`
}

func (s *Server) handleS3ListBuckets(w http.ResponseWriter, r *http.Request) {
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodGet, "/", nil, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not reach MinIO: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	var parsed listBucketsXML
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed); err != nil {
		writeError(w, http.StatusBadGateway, "invalid S3 bucket list XML: "+err.Error())
		return
	}
	buckets := make([]S3Bucket, 0, len(parsed.Buckets))
	for _, b := range parsed.Buckets {
		buckets = append(buckets, S3Bucket{Name: b.Name, CreationDate: b.CreationDate})
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Name < buckets[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{
		"instance": inst.ID,
		"endpoint": inst.Endpoint,
		"buckets":  buckets,
	})
}

func (s *Server) handleS3CreateBucket(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Instance string `json:"instance"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateS3Bucket(req.Name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.resolveS3Instance(r.Context(), req.Instance)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodPut, "/"+req.Name, nil, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created": true, "name": req.Name})
}

func (s *Server) handleS3DeleteBucket(w http.ResponseWriter, r *http.Request) {
	bucket := strings.TrimSpace(r.PathValue("bucket"))
	if err := validateS3Bucket(bucket); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodDelete, "/"+bucket, nil, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "name": bucket})
}

type listObjectsV2XML struct {
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	Contents []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
	IsTruncated bool `xml:"IsTruncated"`
}

func (s *Server) handleS3ListObjects(w http.ResponseWriter, r *http.Request) {
	bucket := strings.TrimSpace(r.URL.Query().Get("bucket"))
	if err := validateS3Bucket(bucket); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	prefix := r.URL.Query().Get("prefix")
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	q := url.Values{
		"list-type": {"2"},
		"delimiter": {"/"},
		"max-keys":  {"500"},
	}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodGet, "/"+bucket, q, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	var parsed listObjectsV2XML
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&parsed); err != nil {
		writeError(w, http.StatusBadGateway, "invalid S3 object list XML: "+err.Error())
		return
	}
	folders := make([]string, 0, len(parsed.CommonPrefixes))
	for _, cp := range parsed.CommonPrefixes {
		if cp.Prefix != "" && cp.Prefix != prefix {
			folders = append(folders, cp.Prefix)
		}
	}
	objects := make([]S3Object, 0, len(parsed.Contents))
	for _, obj := range parsed.Contents {
		if obj.Key == prefix {
			continue
		}
		objects = append(objects, S3Object{
			Key:          obj.Key,
			Size:         obj.Size,
			LastModified: obj.LastModified,
			ETag:         strings.Trim(obj.ETag, `"`),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance":  inst.ID,
		"bucket":    bucket,
		"prefix":    prefix,
		"folders":   folders,
		"objects":   objects,
		"truncated": parsed.IsTruncated,
	})
}

func (s *Server) handleS3UploadObject(w http.ResponseWriter, r *http.Request) {
	bucket := strings.TrimSpace(r.URL.Query().Get("bucket"))
	if err := validateS3Bucket(bucket); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	var key, contentType string
	var data []byte
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxS3UploadBytes+64<<10)
		if err := r.ParseMultipartForm(maxS3UploadBytes); err != nil {
			writeError(w, http.StatusBadRequest, "failed to parse upload (max 25 MB): "+err.Error())
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "file field is required")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxS3UploadBytes+1))
		if err != nil || len(data) > maxS3UploadBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "file exceeds 25 MB upload limit")
			return
		}
		key = strings.TrimLeft(strings.TrimSpace(r.FormValue("key")), "/")
		if key == "" {
			prefix := strings.TrimLeft(strings.TrimSpace(r.FormValue("prefix")), "/")
			cleanName := path.Base(strings.ReplaceAll(hdr.Filename, "\\", "/"))
			key = prefix + cleanName
		}
		contentType = hdr.Header.Get("Content-Type")
	} else {
		key = strings.TrimLeft(strings.TrimSpace(r.URL.Query().Get("key")), "/")
		data, err = io.ReadAll(io.LimitReader(r.Body, maxS3UploadBytes+1))
		if err != nil || len(data) > maxS3UploadBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "upload exceeds 25 MB limit")
			return
		}
		contentType = ct
	}
	if err := validateS3Key(key); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if contentType == "" || contentType == "application/octet-stream" {
		if byExt := mime.TypeByExtension(path.Ext(key)); byExt != "" {
			contentType = byExt
		} else if len(data) > 0 {
			contentType = http.DetectContentType(data)
		} else {
			contentType = "application/octet-stream"
		}
	}

	resp, err := s.doS3(r.Context(), inst, http.MethodPut, "/"+bucket+"/"+key, nil, data, contentType)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"uploaded":     true,
		"bucket":       bucket,
		"key":          key,
		"size":         len(data),
		"content_type": contentType,
	})
}

func isPreviewableTextCT(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.HasPrefix(ct, "text/") ||
		strings.Contains(ct, "json") ||
		strings.Contains(ct, "xml") ||
		strings.Contains(ct, "javascript") ||
		strings.Contains(ct, "yaml") ||
		strings.Contains(ct, "csv")
}

func isSafeInlineImageCT(ct string) bool {
	ct = strings.ToLower(strings.Split(ct, ";")[0])
	switch strings.TrimSpace(ct) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif":
		return true
	}
	return false
}

func (s *Server) handleS3GetObject(w http.ResponseWriter, r *http.Request) {
	bucket := strings.TrimSpace(r.URL.Query().Get("bucket"))
	key := strings.TrimLeft(r.URL.Query().Get("key"), "/")
	if err := validateS3Bucket(bucket); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateS3Key(key); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodGet, "/"+bucket+"/"+key, nil, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	if r.URL.Query().Get("raw") == "1" && isSafeInlineImageCT(ct) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 10<<20))
		return
	}

	previewKind := "binary"
	var textPreview string
	var truncated bool
	if isSafeInlineImageCT(ct) {
		previewKind = "image"
	} else if isPreviewableTextCT(ct) {
		previewKind = "text"
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxS3PreviewBytes+1))
		if len(raw) > maxS3PreviewBytes {
			truncated = true
			raw = raw[:maxS3PreviewBytes]
		}
		textPreview = string(raw)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":        bucket,
		"key":           key,
		"content_type":  ct,
		"size":          resp.ContentLength,
		"etag":          strings.Trim(resp.Header.Get("ETag"), `"`),
		"last_modified": resp.Header.Get("Last-Modified"),
		"preview_kind":  previewKind,
		"text":          textPreview,
		"truncated":     truncated,
	})
}

func (s *Server) handleS3DeleteObject(w http.ResponseWriter, r *http.Request) {
	bucket := strings.TrimSpace(r.URL.Query().Get("bucket"))
	key := strings.TrimLeft(r.URL.Query().Get("key"), "/")
	if err := validateS3Bucket(bucket); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateS3Key(key); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.resolveS3Instance(r.Context(), r.URL.Query().Get("instance"))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp, err := s.doS3(r.Context(), inst, http.MethodDelete, "/"+bucket+"/"+key, nil, nil, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		writeError(w, resp.StatusCode, parseS3Error(resp))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "bucket": bucket, "key": key})
}
