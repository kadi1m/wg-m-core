package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Programs are the builds for other machines that travel in the hub's image.
// New machines get one from the join page, joined ones update over the VPN.
type Programs struct {
	dir  string
	once sync.Once
	sums map[string]string
}

var programNames = []string{"linux-amd64", "linux-arm64"}

// Manifest tells a machine what the hub has.
type Manifest struct {
	Version string            `json:"version"`
	SHA256  map[string]string `json:"sha256"`
}

func (p *Programs) manifest() Manifest {
	p.once.Do(func() {
		p.sums = map[string]string{}
		for _, n := range programNames {
			if sum, err := fileHash(filepath.Join(p.dir, n)); err == nil {
				p.sums[n] = sum
			}
		}
	})
	return Manifest{Version: version, SHA256: p.sums}
}

func (p *Programs) serve(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	if p.manifest().SHA256[name] == "" {
		return &Error{Status: 404, Code: "not_found", Message: "there is no program for this kind of machine"}
	}
	// Longer than other answers may take: this is several megabytes.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(p.dir, name))
	return nil
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
