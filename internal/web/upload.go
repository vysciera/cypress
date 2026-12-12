package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"

	d "cypress/internal/dendrophylax"
)

// upload is a multipart form whose file was spooled to disk while being hashed,
// so Dendrophylax can be told its SHA-256 before receiving it.
type upload struct {
	Fields map[string]string
	File   *os.File
	Size   int64
	SHA256 string
}

func (u *upload) Close() {
	if u.File != nil {
		u.File.Close()
		os.Remove(u.File.Name())
	}
}

// Forward sends the spooled archive to Dendrophylax as a release.
func (u *upload) Forward(ctx context.Context, client *d.Client, appID, kind, version, notes string) (d.Release, error) {
	if kind != "static" && kind != "source" {
		return d.Release{}, errors.New("choose static site or source ZIP")
	}
	if _, err := u.File.Seek(0, io.SeekStart); err != nil {
		return d.Release{}, err
	}
	return client.UploadArchive(ctx, appID, kind, u.SHA256, u.Size, version, notes, u.File)
}

// receiveUpload reads a multipart form, streaming its one file to a temporary
// file under the data directory. The CSRF field must come before the file.
func (s *Server) receiveUpload(w http.ResponseWriter, r *http.Request) (*upload, error) {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, errors.New("the form was not sent as multipart")
	}
	u := &upload{Fields: map[string]string{}}
	csrfChecked := false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			u.Close()
			return nil, errors.New("the upload was interrupted or is too large")
		}
		if part.FormName() == "file" && part.FileName() != "" {
			if !csrfChecked {
				u.Close()
				return nil, errors.New("the form expired; reload the page and try again")
			}
			if err := u.spool(part, s.cfg.DataDir, s.cfg.MaxUploadBytes); err != nil {
				u.Close()
				return nil, err
			}
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, 64<<10))
		if err != nil {
			u.Close()
			return nil, err
		}
		u.Fields[part.FormName()] = string(value)
		if part.FormName() == "csrf" {
			csrfChecked = s.validCSRFValue(r, string(value))
			if !csrfChecked {
				u.Close()
				return nil, errors.New("the form expired; reload the page and try again")
			}
		}
	}
	if !csrfChecked {
		u.Close()
		return nil, errors.New("the form expired; reload the page and try again")
	}
	return u, nil
}

func (s *Server) validCSRFValue(r *http.Request, value string) bool {
	clone := r.Clone(r.Context())
	clone.Header.Set("X-CSRF-Token", value)
	return s.sessions.ValidCSRF(clone)
}

func (u *upload) spool(part *multipart.Part, dataDir string, limit int64) error {
	dir := filepath.Join(dataDir, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "upload-*.zip")
	if err != nil {
		return err
	}
	u.File = file
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(part, limit+1))
	if err != nil {
		return errors.New("the upload was interrupted")
	}
	if n > limit {
		return errors.New("the file is larger than the upload limit")
	}
	if n == 0 {
		return errors.New("the file is empty")
	}
	u.Size = n
	u.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return nil
}
