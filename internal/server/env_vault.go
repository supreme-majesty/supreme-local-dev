package server

// Encrypted Team Env Vault (.sld/vault.enc): encrypts project .env secrets with
// AES-256-GCM + PBKDF2-HMAC-SHA256 so teams can safely commit encrypted
// development secrets to Git and unseal them in one click or via `sld team apply`.
// The vault passphrase is NEVER persisted on disk.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	vaultFileName         = "vault.enc"
	vaultVersion          = 1
	vaultCipher           = "aes-256-gcm"
	vaultKDF              = "pbkdf2-sha256"
	vaultPBKDF2Iterations = 310000
	vaultAAD              = "sld-env-vault-v1"
	minVaultPassphraseLen = 8
	maxVaultFileSize      = 2 << 20 // 2 MiB safety cap
)

type envVaultFile struct {
	Version    int       `json:"version"`
	Cipher     string    `json:"cipher"`
	KDF        string    `json:"kdf"`
	Iterations int       `json:"iterations"`
	Salt       string    `json:"salt"`
	Nonce      string    `json:"nonce"`
	Ciphertext string    `json:"ciphertext"`
	KeyNames   []string  `json:"key_names"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type envVaultPayload struct {
	Secrets   map[string]string `json:"secrets"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type envVaultStatus struct {
	Exists     bool      `json:"exists"`
	Path       string    `json:"path"`
	Cipher     string    `json:"cipher,omitempty"`
	KDF        string    `json:"kdf,omitempty"`
	Iterations int       `json:"iterations,omitempty"`
	KeyCount   int       `json:"key_count"`
	KeyNames   []string  `json:"key_names"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
}

type envVaultPreviewEntry struct {
	Key          string `json:"key"`
	PresentInEnv bool   `json:"present_in_env"`
	Differs      bool   `json:"differs"`
	MaskedValue  string `json:"masked_value"`
	Value        string `json:"value,omitempty"`
}

func (s *Server) registerEnvVault(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/vault/keygen", s.handleVaultKeygen)
	mux.HandleFunc("GET /api/v2/projects/{id}/vault", s.handleGetProjectVault)
	mux.HandleFunc("POST /api/v2/projects/{id}/vault/seal", s.handleSealProjectVault)
	mux.HandleFunc("POST /api/v2/projects/{id}/vault/unseal", s.handleUnsealProjectVault)
	mux.HandleFunc("DELETE /api/v2/projects/{id}/vault", s.handleDeleteProjectVault)
}

func vaultPath(root string) string {
	return filepath.Join(root, ".sld", vaultFileName)
}

func sealVaultPayload(secrets map[string]string, passphrase string) (*envVaultFile, error) {
	passphrase = strings.TrimSpace(passphrase)
	if len(passphrase) < minVaultPassphraseLen {
		return nil, fmt.Errorf("passphrase must be at least %d characters", minVaultPassphraseLen)
	}
	if len(secrets) == 0 {
		return nil, errors.New("at least one environment key is required to seal")
	}

	keys := make([]string, 0, len(secrets))
	cleaned := make(map[string]string, len(secrets))
	for k, v := range secrets {
		k = strings.TrimSpace(k)
		if !teamEnvKeyRe.MatchString(k) {
			return nil, fmt.Errorf("invalid env key %q", k)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("env value for %q must be single-line", k)
		}
		cleaned[k] = v
		keys = append(keys, k)
	}
	sort.Strings(keys)

	now := time.Now().UTC()
	plaintext, err := json.Marshal(envVaultPayload{Secrets: cleaned, UpdatedAt: now})
	if err != nil {
		return nil, err
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	derivedKey, err := pbkdf2.Key(sha256.New, passphrase, salt, vaultPBKDF2Iterations, 32)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(derivedKey)
	clear(derivedKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, []byte(vaultAAD))

	return &envVaultFile{
		Version:    vaultVersion,
		Cipher:     vaultCipher,
		KDF:        vaultKDF,
		Iterations: vaultPBKDF2Iterations,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
		KeyNames:   keys,
		UpdatedAt:  now,
	}, nil
}

func unsealVaultFile(vf *envVaultFile, passphrase string) (*envVaultPayload, error) {
	passphrase = strings.TrimSpace(passphrase)
	if passphrase == "" {
		return nil, errors.New("passphrase is required")
	}
	if vf == nil || vf.Version != vaultVersion || vf.Cipher != vaultCipher || vf.KDF != vaultKDF {
		return nil, errors.New("unsupported or invalid vault format")
	}
	if vf.Iterations < 100000 || vf.Iterations > 2000000 {
		return nil, errors.New("unsupported vault KDF iteration count")
	}
	salt, err := base64.StdEncoding.DecodeString(vf.Salt)
	if err != nil || len(salt) < 16 {
		return nil, errors.New("corrupted vault salt")
	}
	nonce, err := base64.StdEncoding.DecodeString(vf.Nonce)
	if err != nil {
		return nil, errors.New("corrupted vault nonce")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(vf.Ciphertext)
	if err != nil {
		return nil, errors.New("corrupted vault ciphertext")
	}

	derivedKey, err := pbkdf2.Key(sha256.New, passphrase, salt, vf.Iterations, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derivedKey)
	clear(derivedKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("invalid vault nonce length")
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, []byte(vaultAAD))
	if err != nil {
		return nil, errors.New("incorrect passphrase or tampered vault")
	}
	var payload envVaultPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return nil, errors.New("corrupted vault payload")
	}
	return &payload, nil
}

func readVaultFile(root string) (*envVaultFile, error) {
	p := vaultPath(root)
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("refusing to read non-regular or symlinked vault.enc")
	}
	if fi.Size() > maxVaultFileSize {
		return nil, fmt.Errorf("vault.enc exceeds maximum allowed size (%d bytes)", maxVaultFileSize)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var vf envVaultFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		return nil, fmt.Errorf("invalid vault.enc JSON: %w", err)
	}
	return &vf, nil
}

func vaultStatusFromFile(vf *envVaultFile) envVaultStatus {
	if vf == nil {
		return envVaultStatus{
			Exists:   false,
			Path:     ".sld/" + vaultFileName,
			KeyNames: []string{},
		}
	}
	names := append([]string(nil), vf.KeyNames...)
	if names == nil {
		names = []string{}
	}
	return envVaultStatus{
		Exists:     true,
		Path:       ".sld/" + vaultFileName,
		Cipher:     vf.Cipher,
		KDF:        vf.KDF,
		Iterations: vf.Iterations,
		KeyCount:   len(names),
		KeyNames:   names,
		UpdatedAt:  vf.UpdatedAt,
	}
}

func maskVaultValue(v string) string {
	if v == "" {
		return "(empty)"
	}
	if len(v) <= 6 {
		return "••••••"
	}
	return "••••••" + v[len(v)-3:]
}

func (s *Server) mergeVaultSecretsIntoEnv(ctx context.Context, root string, secrets map[string]string, overwrite bool) (added, updated, skipped int, err error) {
	envPath := filepath.Join(root, ".env")
	if fi, stErr := os.Lstat(envPath); stErr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return 0, 0, 0, errors.New("refusing to modify symlinked .env")
	}
	existingData, err := os.ReadFile(envPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, 0, 0, err
	}

	existingVars := parseEnv(existingData)
	existingMap := map[string]string{}
	for _, ev := range existingVars {
		existingMap[ev.Key] = ev.Value
	}

	lines := []string{}
	if len(existingData) > 0 {
		rawText := strings.ReplaceAll(string(existingData), "\r\n", "\n")
		rawText = strings.TrimSuffix(rawText, "\n")
		lines = strings.Split(rawText, "\n")
	}

	seen := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		kRaw, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		hasExport := strings.HasPrefix(trimmed, "export ")
		k := strings.TrimSpace(strings.TrimPrefix(kRaw, "export "))
		val, inVault := secrets[k]
		if !inVault || seen[k] {
			continue
		}
		seen[k] = true
		cur := existingMap[k]
		prefix := k + "="
		if hasExport {
			prefix = "export " + prefix
		}
		if strings.TrimSpace(cur) == "" {
			lines[i] = prefix + quoteEnv(val)
			added++
		} else if cur == val {
			skipped++
		} else if overwrite {
			lines[i] = prefix + quoteEnv(val)
			updated++
		} else {
			skipped++
		}
	}

	missing := make([]string, 0, len(secrets))
	for k := range secrets {
		if !seen[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		lines = append(lines, k+"="+quoteEnv(secrets[k]))
		added++
	}

	if added == 0 && updated == 0 {
		return 0, 0, skipped, nil
	}

	out := strings.Join(lines, "\n") + "\n"
	if err := s.writeProjectFile(ctx, root, envPath, []byte(out)); err != nil {
		return 0, 0, 0, err
	}
	return added, updated, skipped, nil
}

func (s *Server) handleVaultKeygen(w http.ResponseWriter, r *http.Request) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	key := "sld_vault_" + base64.RawURLEncoding.EncodeToString(buf)
	writeJSON(w, http.StatusOK, map[string]any{"key": key})
}

func (s *Server) handleGetProjectVault(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	vf, err := readVaultFile(p.Root)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusOK, vaultStatusFromFile(nil))
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, vaultStatusFromFile(vf))
}

func (s *Server) handleSealProjectVault(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Passphrase string            `json:"passphrase"`
		Keys       []string          `json:"keys"`
		Secrets    map[string]string `json:"secrets"`
		IncludeAll bool              `json:"include_all"`
	}
	if err := decodeBody(r, 256<<10, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	toSeal := map[string]string{}
	if len(req.Secrets) > 0 {
		for k, v := range req.Secrets {
			toSeal[k] = v
		}
	} else {
		envVars, _, hasEnv, err := readProjectEnvVars(p.Root, ".env")
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !hasEnv || len(envVars) == 0 {
			writeError(w, http.StatusConflict, "project has no .env file with variables to seal")
			return
		}
		if len(req.Keys) > 0 {
			want := map[string]bool{}
			for _, k := range req.Keys {
				want[strings.TrimSpace(k)] = true
			}
			for _, ev := range envVars {
				if want[ev.Key] {
					toSeal[ev.Key] = ev.Value
				}
			}
		} else if req.IncludeAll {
			for _, ev := range envVars {
				if strings.TrimSpace(ev.Value) != "" {
					toSeal[ev.Key] = ev.Value
				}
			}
		} else {
			// Default: seal sensitive keys first; if none match, seal all non-empty keys.
			for _, ev := range envVars {
				if strings.TrimSpace(ev.Value) == "" {
					continue
				}
				if secretEnvKeyRe.MatchString(ev.Key) || sanitizeEnvValue(ev.Key, ev.Value) != ev.Value {
					toSeal[ev.Key] = ev.Value
				}
			}
			if len(toSeal) == 0 {
				for _, ev := range envVars {
					if strings.TrimSpace(ev.Value) != "" {
						toSeal[ev.Key] = ev.Value
					}
				}
			}
		}
	}

	vf, err := sealVaultPayload(toSeal, req.Passphrase)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	target := vaultPath(p.Root)
	if fi, stErr := os.Lstat(target); stErr == nil && fi.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusConflict, "refusing to overwrite symlinked .sld/vault.enc")
		return
	}
	raw, err := json.MarshalIndent(vf, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raw = append(raw, '\n')
	if err := s.writeProjectFile(r.Context(), p.Root, target, raw); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, vaultStatusFromFile(vf))
}

func (s *Server) handleUnsealProjectVault(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := s.lookup(id)
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
		Apply      bool   `json:"apply"`
		Overwrite  bool   `json:"overwrite"`
		Reveal     bool   `json:"reveal"`
	}
	if err := decodeBody(r, 16<<10, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	vf, err := readVaultFile(p.Root)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "no .sld/vault.enc found for this project")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	payload, err := unsealVaultFile(vf, req.Passphrase)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	if req.Apply {
		// Create a backup of .env before mutating if it exists.
		envPath := filepath.Join(p.Root, ".env")
		if cur, rErr := os.ReadFile(envPath); rErr == nil && len(cur) > 0 {
			_ = s.backupEnv(id, ".env", cur)
		}
		added, updated, skipped, err := s.mergeVaultSecretsIntoEnv(r.Context(), p.Root, payload.Secrets, req.Overwrite)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"applied":   true,
			"key_count": len(payload.Secrets),
			"added":     added,
			"updated":   updated,
			"skipped":   skipped,
		})
		return
	}

	// Preview mode: compare against current .env without modifying disk.
	envVars, _, _, _ := readProjectEnvVars(p.Root, ".env")
	curMap := map[string]string{}
	for _, ev := range envVars {
		curMap[ev.Key] = ev.Value
	}
	keys := make([]string, 0, len(payload.Secrets))
	for k := range payload.Secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]envVaultPreviewEntry, 0, len(keys))
	for _, k := range keys {
		val := payload.Secrets[k]
		cur, present := curMap[k]
		entry := envVaultPreviewEntry{
			Key:          k,
			PresentInEnv: present && strings.TrimSpace(cur) != "",
			Differs:      cur != val,
			MaskedValue:  maskVaultValue(val),
		}
		if req.Reveal {
			entry.Value = val
		}
		entries = append(entries, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"applied":   false,
		"key_count": len(entries),
		"entries":   entries,
	})
}

func (s *Server) handleDeleteProjectVault(w http.ResponseWriter, r *http.Request) {
	p, ok := s.lookup(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	target := vaultPath(p.Root)
	fi, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, "vault not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusConflict, "refusing to delete non-regular or symlinked vault.enc")
		return
	}
	if err := os.Remove(target); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

