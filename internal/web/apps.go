package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	d "cypress/internal/dendrophylax"
)

type dashboardData struct {
	Status   *d.Status
	Host     map[string]any
	StatusEr string
	Apps     []d.AppEntry
	Jobs     []d.Job
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	data := dashboardData{}
	if status, err := s.d.Status(ctx); err == nil {
		data.Status = &status
		_ = json.Unmarshal(status.Host, &data.Host)
	} else {
		data.StatusEr = err.Error()
	}
	data.Apps, _ = s.d.Applications(ctx)
	data.Apps = slices.DeleteFunc(data.Apps, func(a d.AppEntry) bool { return a.Application.Spec.Desired == "absent" })
	data.Jobs, _ = s.d.Jobs(ctx, "", 10)
	s.render(w, r, http.StatusOK, "dashboard", View{Title: "applications", Data: data})
}

func newAppID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "app_" + hex.EncodeToString(buf)
}

type newAppData struct {
	Management string
}

func (s *Server) newApplication(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	data := newAppData{}
	if status, err := s.d.Status(ctx); err == nil {
		data.Management = status.ManagementHostname
	}
	s.render(w, r, http.StatusOK, "new", View{Title: "new application", Data: data})
}

// createApplication makes the first release, then stores revision 1.
func (s *Server) createApplication(w http.ResponseWriter, r *http.Request) {
	upload, err := s.receiveUpload(w, r)
	if err != nil {
		back(w, r, "/applications/new", "", err)
		return
	}
	defer upload.Close()
	f := upload.Fields
	ctx, cancel := s.ctx(r)
	defer cancel()

	id := newAppID()
	kind := f["kind"]
	var release d.Release
	switch kind {
	case "image":
		release, err = s.d.CreateImageRelease(ctx, id, strings.TrimSpace(f["image"]), strings.TrimSpace(f["digest"]), f["version"], f["notes"])
	case "static", "source":
		if upload.File == nil {
			err = errors.New("choose a ZIP file to upload")
			break
		}
		release, err = upload.Forward(ctx, s.d, id, kind, f["version"], f["notes"])
	default:
		err = errors.New("choose what the application runs")
	}
	if err != nil {
		back(w, r, "/applications/new", "", err)
		return
	}

	spec := d.Spec{
		Name:        strings.TrimSpace(f["name"]),
		Slug:        strings.TrimSpace(f["slug"]),
		Description: strings.TrimSpace(f["description"]),
		Release:     release.ID,
		Desired:     "running",
		Visibility:  "public",
	}
	if f["start"] == "" {
		spec.Desired = "stopped"
	}
	if host := strings.TrimSpace(f["domain"]); host != "" {
		spec.Domains = []d.Domain{{Hostname: host, Primary: true, Enabled: true}}
	}
	service := spec.Routed()
	if release.Runtime() == "container" {
		service.PersistentPath = strings.TrimSpace(f["persistent_path"])
		if service.PersistentPath == "" {
			service.PersistentPath = "/data"
		}
	}
	if path := strings.TrimSpace(f["health_path"]); path != "" {
		spec.Health = &d.HealthCheck{Path: path}
	}
	if _, err := s.d.PutSpec(ctx, id, spec, 0); err != nil {
		_ = s.d.JSON(ctx, "DELETE", d.AppPath(id, "releases", release.ID), nil, nil)
		back(w, r, "/applications/new", "", err)
		return
	}
	back(w, r, "/applications/"+id, "application created; it is being deployed", nil)
}

type appData struct {
	ID        string
	App       d.Application
	Spec      d.Spec
	Service   d.Service
	Runtime   string
	Status    *d.RuntimeStatus
	StatusErr string
	Releases  []d.Release
	Active    *d.Release
	Revisions []d.Revision
	Secrets   []appSecret
	Storage   *d.Storage
	Jobs      []d.Job
	ActiveJob *d.Job
}

type appSecret struct {
	Name      string
	As        string
	UpdatedAt int64
}

func (s *Server) loadApp(ctx context.Context, id string) (appData, error) {
	entry, err := s.d.Application(ctx, id)
	if err != nil {
		return appData{}, err
	}
	data := appData{ID: id, App: entry.Application, Spec: entry.Application.Spec, Status: entry.Status}
	data.Service = *data.Spec.Routed()
	data.Releases, _ = s.d.Releases(ctx, id)
	data.Runtime = "container"
	for i := range data.Releases {
		if data.Releases[i].ID == data.Spec.Release {
			data.Active = &data.Releases[i]
			data.Runtime = data.Releases[i].Runtime()
		}
	}
	if status, err := s.d.RuntimeStatus(ctx, id); err == nil {
		data.Status = &status
	} else {
		data.StatusErr = err.Error()
	}
	data.Revisions, _ = s.d.Revisions(ctx, id)
	if len(data.Revisions) > 15 {
		data.Revisions = data.Revisions[:15]
	}
	secrets, _ := s.d.Secrets(ctx, id)
	for _, secret := range secrets {
		as := "unused"
		switch {
		case contains(data.Service.Secrets, secret.Name):
			as = "file"
		case contains(data.Service.SecretEnv, secret.Name):
			as = "env"
		}
		data.Secrets = append(data.Secrets, appSecret{Name: secret.Name, As: as, UpdatedAt: secret.UpdatedAt})
	}
	if data.Runtime == "container" {
		if storage, err := s.d.Storage(ctx, id); err == nil {
			data.Storage = &storage
		}
	}
	data.Jobs, _ = s.d.Jobs(ctx, id, 10)
	for i := range data.Jobs {
		if data.Jobs[i].Active() {
			data.ActiveJob = &data.Jobs[i]
			break
		}
	}
	return data, nil
}

func (s *Server) application(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	data, err := s.loadApp(ctx, r.PathValue("id"))
	if err != nil {
		status := http.StatusBadGateway
		if d.IsStatus(err, http.StatusNotFound) {
			status = http.StatusNotFound
		}
		s.fail(w, r, status, err.Error())
		return
	}
	s.render(w, r, http.StatusOK, "app", View{Title: data.Spec.Name, Data: data})
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	id := r.PathValue("id")
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	if tail <= 0 {
		tail = 300
	}
	logs, err := s.d.Logs(ctx, id, tail)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err.Error())
		return
	}
	s.render(w, r, http.StatusOK, "logs", View{Title: "logs", Data: map[string]any{"ID": id, "Logs": logs, "Tail": tail}})
}

// editSpec reads the current spec, applies change, and stores it as a new
// revision only if nobody else changed it meanwhile.
func (s *Server) editSpec(ctx context.Context, id string, change func(*d.Spec) error) error {
	entry, err := s.d.Application(ctx, id)
	if err != nil {
		return err
	}
	spec := entry.Application.Spec
	if err := change(&spec); err != nil {
		return err
	}
	_, err = s.d.PutSpec(ctx, id, spec, entry.Application.CurrentRevision)
	return err
}

type action func(ctx context.Context, r *http.Request, id string) (string, error)

func (s *Server) appActions() map[string]http.HandlerFunc {
	actions := map[string]action{
		"settings":          s.saveSettings,
		"limits":            s.saveLimits,
		"showcase":          s.setShowcase,
		"state":             s.setState,
		"remove":            s.remove,
		"domains/add":       s.addDomain,
		"domains/remove":    s.removeDomain,
		"domains/primary":   s.primaryDomain,
		"domains/toggle":    s.toggleDomain,
		"env/set":           s.setEnv,
		"env/delete":        s.deleteEnv,
		"env/import":        s.importEnv,
		"secrets/set":       s.setSecret,
		"secrets/delete":    s.deleteSecret,
		"releases/image":    s.addImageRelease,
		"releases/activate": s.activateRelease,
		"releases/delete":   s.deleteRelease,
		"rollback":          s.rollback,
		"restart":           s.command("restart", nil),
		"reconcile":         s.command("reconcile", nil),
		"snapshot":          s.snapshot,
		"restore":           s.restore,
		"reset":             s.reset,
		"clone":             s.clone,
	}
	handlers := map[string]http.HandlerFunc{}
	for name, act := range actions {
		handlers[name] = func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			ctx, cancel := s.ctx(r)
			defer cancel()
			msg, err := act(ctx, r, id)
			to := "/applications/" + id
			if strings.HasPrefix(msg, "redirect:") {
				to, msg = strings.TrimPrefix(msg, "redirect:"), "done"
			}
			back(w, r, to, msg, err)
		}
	}
	return handlers
}

func form(r *http.Request, key string) string { return strings.TrimSpace(r.PostFormValue(key)) }

func (s *Server) saveSettings(ctx context.Context, r *http.Request, id string) (string, error) {
	return "settings saved", s.editSpec(ctx, id, func(spec *d.Spec) error {
		for field, target := range map[string]*string{"name": &spec.Name, "slug": &spec.Slug, "description": &spec.Description, "visibility": &spec.Visibility} {
			if r.PostForm.Has(field) {
				*target = form(r, field)
			}
		}
		if !r.PostForm.Has("health_path") {
			return nil
		}
		if path := form(r, "health_path"); path != "" {
			timeout, _ := strconv.Atoi(form(r, "health_timeout"))
			spec.Health = &d.HealthCheck{Path: path, TimeoutSeconds: timeout}
		} else {
			spec.Health = nil
		}
		if r.PostForm.Has("persistent_path") {
			spec.Routed().PersistentPath = form(r, "persistent_path")
		}
		return nil
	})
}

// saveLimits stores the container limits and snapshot exclusions. A blank
// field means the host default.
func (s *Server) saveLimits(ctx context.Context, r *http.Request, id string) (string, error) {
	limits := &d.Limits{}
	for field, target := range map[string]**int{
		"memory_mb": &limits.MemoryMB, "cpu_percent": &limits.CPUPercent,
		"tmp_mb": &limits.TmpMB, "stop_timeout_seconds": &limits.StopTimeoutSeconds,
	} {
		raw := form(r, field)
		if raw == "" {
			continue
		}
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return "", fmt.Errorf("%s must be a positive whole number", strings.ReplaceAll(field, "_", " "))
		}
		*target = &value
	}
	if limits.Empty() {
		limits = nil
	}
	var exclude []string
	for _, line := range strings.Split(r.PostFormValue("snapshot_exclude"), "\n") {
		if path := strings.Trim(strings.TrimSpace(line), "/"); path != "" && !contains(exclude, path) {
			exclude = append(exclude, path)
		}
	}
	return "limits saved", s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		service.Limits = limits
		service.SnapshotExclude = exclude
		return nil
	})
}

func (s *Server) setState(ctx context.Context, r *http.Request, id string) (string, error) {
	state := form(r, "desired")
	if state != "running" && state != "stopped" {
		return "", errors.New("unknown state")
	}
	return "the application will be " + state, s.editSpec(ctx, id, func(spec *d.Spec) error {
		spec.Desired = state
		return nil
	})
}

// remove tears the application down (desired: absent). Data and snapshots stay.
func (s *Server) remove(ctx context.Context, r *http.Request, id string) (string, error) {
	err := s.editSpec(ctx, id, func(spec *d.Spec) error {
		want := spec.Slug
		if want == "" {
			want = spec.Name
		}
		if form(r, "confirm") != want {
			return fmt.Errorf("type %q to confirm", want)
		}
		spec.Desired = "absent"
		return nil
	})
	if err != nil {
		return "", err
	}
	return "redirect:/dashboard", nil
}

func (s *Server) addDomain(ctx context.Context, r *http.Request, id string) (string, error) {
	host := strings.ToLower(strings.TrimSuffix(form(r, "hostname"), "."))
	if host == "" {
		return "", errors.New("enter a hostname")
	}
	return "domain added", s.editSpec(ctx, id, func(spec *d.Spec) error {
		for _, existing := range spec.Domains {
			if strings.EqualFold(existing.Hostname, host) {
				return fmt.Errorf("%s is already listed", host)
			}
		}
		primary := r.PostFormValue("primary") != "" || len(spec.Domains) == 0
		if primary {
			for i := range spec.Domains {
				spec.Domains[i].Primary = false
			}
		}
		spec.Domains = append(spec.Domains, d.Domain{Hostname: host, Primary: primary, Enabled: true})
		return nil
	})
}

func (s *Server) removeDomain(ctx context.Context, r *http.Request, id string) (string, error) {
	host := form(r, "hostname")
	return "domain removed", s.editSpec(ctx, id, func(spec *d.Spec) error {
		spec.Domains = slices.DeleteFunc(spec.Domains, func(x d.Domain) bool { return strings.EqualFold(x.Hostname, host) })
		return nil
	})
}

func (s *Server) primaryDomain(ctx context.Context, r *http.Request, id string) (string, error) {
	host := form(r, "hostname")
	return "primary domain changed", s.editSpec(ctx, id, func(spec *d.Spec) error {
		for i := range spec.Domains {
			spec.Domains[i].Primary = strings.EqualFold(spec.Domains[i].Hostname, host)
		}
		return nil
	})
}

func (s *Server) toggleDomain(ctx context.Context, r *http.Request, id string) (string, error) {
	host := form(r, "hostname")
	return "domain updated", s.editSpec(ctx, id, func(spec *d.Spec) error {
		for i := range spec.Domains {
			if strings.EqualFold(spec.Domains[i].Hostname, host) {
				spec.Domains[i].Enabled = !spec.Domains[i].Enabled
			}
		}
		return nil
	})
}

func upsertEnv(service *d.Service, name, value string) {
	for i := range service.Env {
		if service.Env[i].Name == name {
			service.Env[i].Value = value
			return
		}
	}
	service.Env = append(service.Env, d.EnvVar{Name: name, Value: value})
}

func (s *Server) setEnv(ctx context.Context, r *http.Request, id string) (string, error) {
	name := form(r, "name")
	value := r.PostFormValue("value")
	return name + " saved", s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		if contains(service.Secrets, name) || contains(service.SecretEnv, name) {
			return fmt.Errorf("%s is a secret; set it under secrets", name)
		}
		upsertEnv(service, name, value)
		return nil
	})
}

func (s *Server) deleteEnv(ctx context.Context, r *http.Request, id string) (string, error) {
	name := form(r, "name")
	return name + " removed", s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		service.Env = slices.DeleteFunc(service.Env, func(v d.EnvVar) bool { return v.Name == name })
		return nil
	})
}

// importEnv merges a .env file. Names already used as secrets stay secrets;
// with "classify", secret-looking names become secret environment variables.
func (s *Server) importEnv(ctx context.Context, r *http.Request, id string) (string, error) {
	entries, err := parseEnvFile(r.PostFormValue("content"))
	if err != nil {
		return "", err
	}
	classify := r.PostFormValue("classify") != ""
	entry, err := s.d.Application(ctx, id)
	if err != nil {
		return "", err
	}
	service := entry.Application.Spec.Routed()
	var secrets []envEntry
	var plain []envEntry
	for _, e := range entries {
		if contains(service.Secrets, e.Name) || contains(service.SecretEnv, e.Name) || (classify && likelySecret(e.Name)) {
			secrets = append(secrets, e)
		} else {
			plain = append(plain, e)
		}
	}
	for _, e := range secrets {
		if err := s.d.SetSecret(ctx, id, e.Name, e.Value); err != nil {
			return "", fmt.Errorf("%s: %w", e.Name, err)
		}
	}
	err = s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		for _, e := range plain {
			upsertEnv(service, e.Name, e.Value)
		}
		for _, e := range secrets {
			if !contains(service.Secrets, e.Name) && !contains(service.SecretEnv, e.Name) {
				service.SecretEnv = append(service.SecretEnv, e.Name)
			}
			service.Env = slices.DeleteFunc(service.Env, func(v d.EnvVar) bool { return v.Name == e.Name })
		}
		return nil
	})
	return fmt.Sprintf("imported %d variables and %d secrets", len(plain), len(secrets)), err
}

func (s *Server) exportEnv(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	entry, err := s.d.Application(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+entry.Application.ID+`.env"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(exportEnvFile(*entry.Application.Spec.Routed())))
}

func (s *Server) setSecret(ctx context.Context, r *http.Request, id string) (string, error) {
	name := form(r, "name")
	value := r.PostFormValue("value")
	as := form(r, "as")
	if value == "" {
		return "", errors.New("enter a value")
	}
	if err := s.d.SetSecret(ctx, id, name, value); err != nil {
		return "", err
	}
	err := s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		inFiles, inEnv := contains(service.Secrets, name), contains(service.SecretEnv, name)
		if as == "keep" || (as == "" && (inFiles || inEnv)) {
			return nil
		}
		service.Secrets = slices.DeleteFunc(service.Secrets, func(n string) bool { return n == name })
		service.SecretEnv = slices.DeleteFunc(service.SecretEnv, func(n string) bool { return n == name })
		service.Env = slices.DeleteFunc(service.Env, func(v d.EnvVar) bool { return v.Name == name })
		if as == "env" {
			service.SecretEnv = append(service.SecretEnv, name)
		} else {
			service.Secrets = append(service.Secrets, name)
		}
		return nil
	})
	return name + " saved", err
}

func (s *Server) deleteSecret(ctx context.Context, r *http.Request, id string) (string, error) {
	name := form(r, "name")
	err := s.editSpec(ctx, id, func(spec *d.Spec) error {
		service := spec.Routed()
		service.Secrets = slices.DeleteFunc(service.Secrets, func(n string) bool { return n == name })
		service.SecretEnv = slices.DeleteFunc(service.SecretEnv, func(n string) bool { return n == name })
		return nil
	})
	if err != nil {
		return "", err
	}
	return name + " deleted", s.d.DeleteSecret(ctx, id, name)
}

func (s *Server) addImageRelease(ctx context.Context, r *http.Request, id string) (string, error) {
	release, err := s.d.CreateImageRelease(ctx, id, form(r, "image"), form(r, "digest"), form(r, "version"), form(r, "notes"))
	if err != nil {
		return "", err
	}
	if r.PostFormValue("activate") != "" {
		return "release added and activated", s.editSpec(ctx, id, func(spec *d.Spec) error {
			spec.Release = release.ID
			return nil
		})
	}
	return "release " + release.ID + " added", nil
}

func (s *Server) uploadRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	to := "/applications/" + id
	upload, err := s.receiveUpload(w, r)
	if err != nil {
		back(w, r, to, "", err)
		return
	}
	defer upload.Close()
	ctx, cancel := s.ctx(r)
	defer cancel()
	if upload.File == nil {
		back(w, r, to, "", errors.New("choose a ZIP file"))
		return
	}
	release, err := upload.Forward(ctx, s.d, id, upload.Fields["kind"], upload.Fields["version"], upload.Fields["notes"])
	if err != nil {
		back(w, r, to, "", err)
		return
	}
	if upload.Fields["activate"] != "" {
		err = s.editSpec(ctx, id, func(spec *d.Spec) error {
			spec.Release = release.ID
			return nil
		})
		back(w, r, to, "release uploaded and activated", err)
		return
	}
	back(w, r, to, "release "+release.ID+" uploaded", nil)
}

func (s *Server) activateRelease(ctx context.Context, r *http.Request, id string) (string, error) {
	release := form(r, "release")
	return "release activated; deploying", s.editSpec(ctx, id, func(spec *d.Spec) error {
		spec.Release = release
		return nil
	})
}

func (s *Server) deleteRelease(ctx context.Context, r *http.Request, id string) (string, error) {
	return "release deleted", s.d.JSON(ctx, "DELETE", d.AppPath(id, "releases", form(r, "release")), nil, nil)
}

func (s *Server) rollback(ctx context.Context, r *http.Request, id string) (string, error) {
	revision, err := strconv.ParseInt(form(r, "revision"), 10, 64)
	if err != nil {
		return "", errors.New("choose a revision")
	}
	body := map[string]any{"revision": revision, "restore_data": r.PostFormValue("restore_data") != ""}
	_, err = s.d.Post(ctx, d.AppPath(id, "rollback"), body)
	return fmt.Sprintf("rolling back to revision %d", revision), err
}

func (s *Server) command(name string, body any) action {
	return func(ctx context.Context, r *http.Request, id string) (string, error) {
		job, err := s.d.Post(ctx, d.AppPath(id, name), body)
		return name + " queued (job " + short(job.ID) + ")", err
	}
}

func short(id string) string { return id[:min(8, len(id))] }

func (s *Server) snapshot(ctx context.Context, r *http.Request, id string) (string, error) {
	_, err := s.d.Post(ctx, d.AppPath(id, "snapshots"), map[string]string{"reason": form(r, "reason")})
	return "snapshot queued", err
}

func (s *Server) restore(ctx context.Context, r *http.Request, id string) (string, error) {
	_, err := s.d.Post(ctx, d.AppPath(id, "snapshots", form(r, "snapshot"), "restore"), nil)
	return "restore queued", err
}

func (s *Server) reset(ctx context.Context, r *http.Request, id string) (string, error) {
	entry, err := s.d.Application(ctx, id)
	if err != nil {
		return "", err
	}
	want := entry.Application.Spec.Slug
	if want == "" {
		want = entry.Application.Spec.Name
	}
	if form(r, "confirm") != want {
		return "", fmt.Errorf("type %q to confirm", want)
	}
	_, err = s.d.Post(ctx, d.AppPath(id, "data", "reset"), map[string]bool{"snapshot_first": r.PostFormValue("snapshot_first") != ""})
	return "data reset queued", err
}

func (s *Server) clone(ctx context.Context, r *http.Request, id string) (string, error) {
	body := map[string]any{
		"name":         form(r, "name"),
		"copy_secrets": r.PostFormValue("copy_secrets") != "",
	}
	if slug := form(r, "slug"); slug != "" {
		body["slug"] = slug
	}
	if host := form(r, "domain"); host != "" {
		body["domains"] = []d.Domain{{Hostname: host, Primary: true, Enabled: true}}
	}
	var out struct {
		ApplicationID string `json:"application_id"`
	}
	if err := s.d.JSON(ctx, "POST", d.AppPath(id, "clone"), body, &out); err != nil {
		return "", err
	}
	return "redirect:/applications/" + out.ApplicationID, nil
}

func (s *Server) cleanup(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	_, err := s.d.Post(ctx, "/v1/cleanup", nil)
	back(w, r, "/dashboard", "cleanup queued", err)
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	err := s.d.JSON(ctx, "POST", "/v1/backups", map[string]any{}, nil)
	back(w, r, "/dashboard", "database backup taken", err)
}

func (s *Server) jobs(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	jobs, err := s.d.Jobs(ctx, "", 100)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err.Error())
		return
	}
	s.render(w, r, http.StatusOK, "jobs", View{Title: "jobs", Data: jobs})
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	job, err := s.d.Job(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, http.StatusNotFound, err.Error())
		return
	}
	events, _ := s.d.JobEvents(ctx, job.ID, 0)
	s.render(w, r, http.StatusOK, "job", View{Title: "job " + short(job.ID), Data: map[string]any{"Job": job, "Events": events}})
}

func (s *Server) jobEvents(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	job, err := s.d.Job(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, http.StatusNotFound, err.Error())
		return
	}
	events, err := s.d.JobEvents(ctx, job.ID, after)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"job": job, "events": events})
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	id := r.PathValue("id")
	_, err := s.d.Post(ctx, "/v1/jobs/"+id+"/cancel", nil)
	back(w, r, "/jobs/"+id, "cancellation requested", err)
}
