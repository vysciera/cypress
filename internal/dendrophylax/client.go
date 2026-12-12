// Package dendrophylax is the client for Dendrophylax's API on its Unix socket.
// Cypress holds no application state: everything it shows comes from here.
package dendrophylax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Error is an answer from Dendrophylax other than 2xx.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// IsStatus reports whether err is a Dendrophylax answer with this status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

type Client struct {
	http *http.Client
}

func New(socket string) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true,
		MaxIdleConns:       4,
		IdleConnTimeout:    30 * time.Second,
	}
	return &Client{http: &http.Client{Transport: transport, Timeout: 10 * time.Minute}}
}

// Do sends a request and decodes a JSON answer into out (unless nil).
func (c *Client) Do(ctx context.Context, method, path string, body io.Reader, header http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://dendrophylax"+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("dendrophylax is unreachable: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var payload struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &payload)
		if payload.Error == "" {
			payload.Error = strings.TrimSpace(string(data))
		}
		if payload.Error == "" {
			payload.Error = resp.Status
		}
		return &Error{Status: resp.StatusCode, Message: payload.Error}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (c *Client) JSON(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	header := http.Header{}
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
		header.Set("Content-Type", "application/json")
	}
	return c.Do(ctx, method, path, body, header, out)
}

func AppPath(id string, rest ...string) string {
	path := "/v1/applications/" + url.PathEscape(id)
	for _, part := range rest {
		path += "/" + url.PathEscape(part)
	}
	return path
}

// --- typed views -----------------------------------------------------------

type Status struct {
	Name               string          `json:"name"`
	Version            string          `json:"version"`
	Status             string          `json:"status"`
	Database           string          `json:"database"`
	Jobs               *JobCounts      `json:"jobs"`
	Host               json.RawMessage `json:"host"`
	ManagementHostname string          `json:"management_hostname"`
}

type JobCounts struct {
	Running int64 `json:"running"`
	Queued  int64 `json:"queued"`
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	return s, c.JSON(ctx, "GET", "/v1/status", nil, &s)
}

type Application struct {
	ID              string `json:"id"`
	CurrentRevision int64  `json:"current_revision"`
	Spec            Spec   `json:"spec"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

type AppEntry struct {
	Application Application    `json:"application"`
	Status      *RuntimeStatus `json:"status"`
}

func (c *Client) Applications(ctx context.Context) ([]AppEntry, error) {
	var out struct {
		Applications []AppEntry `json:"applications"`
	}
	return out.Applications, c.JSON(ctx, "GET", "/v1/applications", nil, &out)
}

func (c *Client) Application(ctx context.Context, id string) (AppEntry, error) {
	var out AppEntry
	return out, c.JSON(ctx, "GET", AppPath(id), nil, &out)
}

// PutSpec stores a new revision if the current one is `expected` (0 for new).
func (c *Client) PutSpec(ctx context.Context, id string, spec Spec, expected int64) (Job, error) {
	encoded, err := json.Marshal(spec)
	if err != nil {
		return Job{}, err
	}
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("If-Match", `"`+strconv.FormatInt(expected, 10)+`"`)
	var out struct {
		Job Job `json:"job"`
	}
	return out.Job, c.Do(ctx, "PUT", AppPath(id), bytes.NewReader(encoded), header, &out)
}

func (c *Client) RuntimeStatus(ctx context.Context, id string) (RuntimeStatus, error) {
	var s RuntimeStatus
	return s, c.JSON(ctx, "GET", AppPath(id, "status"), nil, &s)
}

func (c *Client) Logs(ctx context.Context, id string, tail int) (string, error) {
	var out struct {
		Logs string `json:"logs"`
	}
	return out.Logs, c.JSON(ctx, "GET", AppPath(id, "logs")+"?tail="+strconv.Itoa(tail), nil, &out)
}

func (c *Client) Storage(ctx context.Context, id string) (Storage, error) {
	var s Storage
	return s, c.JSON(ctx, "GET", AppPath(id, "storage"), nil, &s)
}

func (c *Client) Revisions(ctx context.Context, id string) ([]Revision, error) {
	var out struct {
		Revisions []Revision `json:"revisions"`
	}
	return out.Revisions, c.JSON(ctx, "GET", AppPath(id, "revisions"), nil, &out)
}

func (c *Client) Releases(ctx context.Context, id string) ([]Release, error) {
	var out struct {
		Releases []Release `json:"releases"`
	}
	return out.Releases, c.JSON(ctx, "GET", AppPath(id, "releases"), nil, &out)
}

func (c *Client) Secrets(ctx context.Context, id string) ([]SecretInfo, error) {
	var out struct {
		Secrets []SecretInfo `json:"secrets"`
	}
	return out.Secrets, c.JSON(ctx, "GET", AppPath(id, "secrets"), nil, &out)
}

func (c *Client) SetSecret(ctx context.Context, id, name, value string) error {
	return c.JSON(ctx, "PUT", AppPath(id, "secrets", name), map[string]string{"value": value}, nil)
}

func (c *Client) DeleteSecret(ctx context.Context, id, name string) error {
	return c.JSON(ctx, "DELETE", AppPath(id, "secrets", name), nil, nil)
}

func (c *Client) Jobs(ctx context.Context, appID string, limit int) ([]Job, error) {
	path := "/v1/jobs"
	if appID != "" {
		path = AppPath(appID, "jobs")
	}
	var out struct {
		Jobs []Job `json:"jobs"`
	}
	return out.Jobs, c.JSON(ctx, "GET", path+"?limit="+strconv.Itoa(limit), nil, &out)
}

func (c *Client) Job(ctx context.Context, id string) (Job, error) {
	var out struct {
		Job Job `json:"job"`
	}
	return out.Job, c.JSON(ctx, "GET", "/v1/jobs/"+url.PathEscape(id), nil, &out)
}

func (c *Client) JobEvents(ctx context.Context, id string, after int64) ([]JobEvent, error) {
	var out struct {
		Events []JobEvent `json:"events"`
	}
	path := "/v1/jobs/" + url.PathEscape(id) + "/events?limit=1000&after=" + strconv.FormatInt(after, 10)
	return out.Events, c.JSON(ctx, "GET", path, nil, &out)
}

// Post sends a command and returns the job it queued (if any).
func (c *Client) Post(ctx context.Context, path string, in any) (Job, error) {
	if in == nil {
		in = map[string]any{}
	}
	var out struct {
		Job Job `json:"job"`
	}
	return out.Job, c.JSON(ctx, "POST", path, in, &out)
}

// UploadArchive streams a ZIP whose SHA-256 is known to Dendrophylax.
func (c *Client) UploadArchive(ctx context.Context, appID, kind, sha256 string, size int64, version, notes string, body io.Reader) (Release, error) {
	q := url.Values{"kind": {kind}, "sha256": {sha256}}
	if version != "" {
		q.Set("version", version)
	}
	if notes != "" {
		q.Set("notes", notes)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://dendrophylax"+AppPath(appID, "releases", "archive")+"?"+q.Encode(), body)
	if err != nil {
		return Release{}, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/zip")
	var out struct {
		Release Release `json:"release"`
	}
	return out.Release, c.send(req, &out)
}

func (c *Client) CreateImageRelease(ctx context.Context, appID, image, digest, version, notes string) (Release, error) {
	in := map[string]string{"image": image}
	for k, v := range map[string]string{"digest": digest, "version": version, "notes": notes} {
		if v != "" {
			in[k] = v
		}
	}
	var out struct {
		Release Release `json:"release"`
	}
	return out.Release, c.JSON(ctx, "POST", AppPath(appID, "releases", "image"), in, &out)
}
