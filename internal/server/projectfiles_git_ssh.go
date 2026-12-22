package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (s *Server) gitSSHDir() string {
	if s.opts.Env == nil {
		return ""
	}
	dir := s.opts.Env.DataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ssh")
}

func (s *Server) gitSSHKeyPaths() (privPath, pubPath, knownHosts string) {
	dir := s.gitSSHDir()
	if dir == "" {
		return "", "", ""
	}
	return filepath.Join(dir, "id_ed25519"), filepath.Join(dir, "id_ed25519.pub"), filepath.Join(dir, "known_hosts")
}

func sshPublicKeyFingerprint(pubLine string) string {
	fields := strings.Fields(pubLine)
	if len(fields) < 2 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + strings.TrimRight(base64.StdEncoding.EncodeToString(sum[:]), "=")
}

// generateEd25519Keypair creates an OpenSSH ed25519 private + public keypair.
// Uses ssh-keygen when present, with a pure-Go fallback so unit tests and minimal
// environments work without external binaries.
func generateEd25519Keypair(privPath, pubPath, comment string) error {
	if err := os.MkdirAll(filepath.Dir(privPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(privPath)
	_ = os.Remove(pubPath)

	if comment == "" {
		comment = "sld@local"
	}

	if _, err := exec.LookPath("ssh-keygen"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh-keygen", "-t", "ed25519", "-N", "", "-C", comment, "-f", privPath)
		if out, err := cmd.CombinedOutput(); err == nil {
			_ = os.Chmod(privPath, 0o600)
			_ = os.Chmod(pubPath, 0o644)
			return nil
		} else {
			_ = out
		}
	}

	// Pure-Go OpenSSH Ed25519 keypair fallback
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	pubBlob := encodeOpenSSHEd25519Pub(pub)
	pubLine := fmt.Sprintf("ssh-ed25519 %s %s\n", base64.StdEncoding.EncodeToString(pubBlob), comment)
	privPEM := encodeOpenSSHEd25519PrivPEM(pub, priv, comment)
	if err := os.WriteFile(privPath, privPEM, 0o600); err != nil {
		return err
	}
	return os.WriteFile(pubPath, []byte(pubLine), 0o644)
}

func appendSSHString(dst []byte, b []byte) []byte {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(b)))
	dst = append(dst, lenBuf[:]...)
	return append(dst, b...)
}

func encodeOpenSSHEd25519Pub(pub ed25519.PublicKey) []byte {
	var b []byte
	b = appendSSHString(b, []byte("ssh-ed25519"))
	b = appendSSHString(b, pub)
	return b
}

func encodeOpenSSHEd25519PrivPEM(pub ed25519.PublicKey, priv ed25519.PrivateKey, comment string) []byte {
	pubBlob := encodeOpenSSHEd25519Pub(pub)
	var check [4]byte
	_, _ = rand.Read(check[:])

	var privBlock []byte
	privBlock = append(privBlock, check[:]...)
	privBlock = append(privBlock, check[:]...)
	privBlock = appendSSHString(privBlock, []byte("ssh-ed25519"))
	privBlock = appendSSHString(privBlock, pub)
	privBlock = appendSSHString(privBlock, priv)
	privBlock = appendSSHString(privBlock, []byte(comment))
	for pad := byte(1); len(privBlock)%8 != 0; pad++ {
		privBlock = append(privBlock, pad)
	}

	var raw []byte
	raw = append(raw, []byte("openssh-key-v1\x00")...)
	raw = appendSSHString(raw, []byte("none"))
	raw = appendSSHString(raw, []byte("none"))
	raw = appendSSHString(raw, nil)
	raw = append(raw, 0, 0, 0, 1) // 1 key
	raw = appendSSHString(raw, pubBlob)
	raw = appendSSHString(raw, privBlock)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "OPENSSH PRIVATE KEY",
		Bytes: raw,
	})
}

// GET /api/v2/git/ssh-key — returns public key metadata (never private key).
func (s *Server) handleGetGitSSHKey(w http.ResponseWriter, r *http.Request) {
	privPath, pubPath, _ := s.gitSSHKeyPaths()
	if privPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false})
		return
	}
	if _, err := os.Stat(privPath); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false})
		return
	}
	pubBytes, _ := os.ReadFile(pubPath)
	pubLine := strings.TrimSpace(string(pubBytes))
	keyType := "ssh"
	if fields := strings.Fields(pubLine); len(fields) > 0 {
		keyType = fields[0]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":      true,
		"public_key":  pubLine,
		"fingerprint": sshPublicKeyFingerprint(pubLine),
		"type":        keyType,
	})
}

// POST /api/v2/git/ssh-key — generate a new ed25519 keypair or import an existing private key.
func (s *Server) handleSaveGitSSHKey(w http.ResponseWriter, r *http.Request) {
	privPath, pubPath, _ := s.gitSSHKeyPaths()
	if privPath == "" {
		writeError(w, http.StatusInternalServerError, "state directory unavailable")
		return
	}
	var body struct {
		Action     string `json:"action"` // "generate" | "import"
		Comment    string `json:"comment"`
		PrivateKey string `json:"private_key"`
		PublicKey  string `json:"public_key"`
	}
	if err := decodeBody(r, 32768, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	gitCredsMu.Lock()
	defer gitCredsMu.Unlock()

	switch body.Action {
	case "", "generate":
		if err := generateEd25519Keypair(privPath, pubPath, strings.TrimSpace(body.Comment)); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	case "import":
		key := strings.TrimSpace(body.PrivateKey)
		if !strings.Contains(key, "PRIVATE KEY-----") {
			writeError(w, http.StatusBadRequest, "valid PEM/OpenSSH private key is required")
			return
		}
		if err := os.MkdirAll(filepath.Dir(privPath), 0o700); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := os.WriteFile(privPath, []byte(key+"\n"), 0o600); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		pub := strings.TrimSpace(body.PublicKey)
		if pub == "" {
			// Derive public key via ssh-keygen -y if available.
			if _, err := exec.LookPath("ssh-keygen"); err == nil {
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				out, err := exec.CommandContext(ctx, "ssh-keygen", "-y", "-f", privPath).Output()
				cancel()
				if err == nil {
					pub = strings.TrimSpace(string(out))
				}
			}
		}
		if pub != "" {
			_ = os.WriteFile(pubPath, []byte(pub+"\n"), 0o644)
		} else {
			_ = os.Remove(pubPath)
		}
	default:
		writeError(w, http.StatusBadRequest, "action must be generate or import")
		return
	}

	pubBytes, _ := os.ReadFile(pubPath)
	pubLine := strings.TrimSpace(string(pubBytes))
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":      true,
		"public_key":  pubLine,
		"fingerprint": sshPublicKeyFingerprint(pubLine),
		"type":        "ssh-ed25519",
	})
}

// DELETE /api/v2/git/ssh-key
func (s *Server) handleDeleteGitSSHKey(w http.ResponseWriter, r *http.Request) {
	privPath, pubPath, _ := s.gitSSHKeyPaths()
	if privPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
		return
	}
	gitCredsMu.Lock()
	_ = os.Remove(privPath)
	_ = os.Remove(pubPath)
	gitCredsMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// gitSSHCommand builds a safe GIT_SSH_COMMAND when SLD has a managed SSH key.
func (s *Server) gitSSHCommand() string {
	privPath, _, knownHosts := s.gitSSHKeyPaths()
	if privPath == "" {
		return ""
	}
	if _, err := os.Stat(privPath); err != nil {
		return ""
	}
	return fmt.Sprintf(
		"ssh -i '%s' -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile='%s'",
		strings.ReplaceAll(privPath, "'", "'\\''"),
		strings.ReplaceAll(knownHosts, "'", "'\\''"),
	)
}

