package dendrophylax

// Spec mirrors Dendrophylax's application spec. Dendrophylax refuses unknown
// fields, so this stays in step with it.
type Spec struct {
	Name        string       `json:"name"`
	Slug        string       `json:"slug,omitempty"`
	Description string       `json:"description,omitempty"`
	Release     string       `json:"release,omitempty"`
	Desired     string       `json:"desired"`
	Visibility  string       `json:"visibility,omitempty"`
	Showcase    bool         `json:"showcase,omitempty"`
	Domains     []Domain     `json:"domains,omitempty"`
	Health      *HealthCheck `json:"health,omitempty"`
	Services    []Service    `json:"services"`
}

type Domain struct {
	Hostname string `json:"hostname"`
	Primary  bool   `json:"primary"`
	Enabled  bool   `json:"enabled"`
}

type HealthCheck struct {
	Path           string `json:"path"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Service struct {
	Name           string   `json:"name"`
	Image          string   `json:"image,omitempty"`
	Env            []EnvVar `json:"env,omitempty"`
	Secrets        []string `json:"secrets,omitempty"`
	SecretEnv      []string `json:"secret_env,omitempty"`
	PersistentPath string   `json:"persistent_path,omitempty"`
	Routed         bool     `json:"routed"`
	// Limits overrides the host's container limits; nil uses the defaults.
	Limits *Limits `json:"limits,omitempty"`
	// SnapshotExclude lists data paths that snapshots skip and restores keep.
	SnapshotExclude []string `json:"snapshot_exclude,omitempty"`
}

type Limits struct {
	MemoryMB           *int `json:"memory_mb,omitempty"`
	CPUPercent         *int `json:"cpu_percent,omitempty"`
	TmpMB              *int `json:"tmp_mb,omitempty"`
	StopTimeoutSeconds *int `json:"stop_timeout_seconds,omitempty"`
}

func (l *Limits) Empty() bool {
	return l == nil || (l.MemoryMB == nil && l.CPUPercent == nil && l.TmpMB == nil && l.StopTimeoutSeconds == nil)
}

// Routed returns the routed service, creating it if the spec has none.
func (s *Spec) Routed() *Service {
	for i := range s.Services {
		if s.Services[i].Routed {
			return &s.Services[i]
		}
	}
	s.Services = append(s.Services, Service{Name: "web", Routed: true})
	return &s.Services[len(s.Services)-1]
}

func (s Spec) PrimaryDomain() string {
	for _, d := range s.Domains {
		if d.Primary && d.Enabled {
			return d.Hostname
		}
	}
	for _, d := range s.Domains {
		if d.Enabled {
			return d.Hostname
		}
	}
	return ""
}

type RuntimeStatus struct {
	AppID        string   `json:"app_id"`
	Desired      string   `json:"desired"`
	State        string   `json:"state"`
	Health       string   `json:"health,omitempty"`
	ContainerID  string   `json:"container_id,omitempty"`
	Revision     int64    `json:"revision,omitempty"`
	ReleaseID    string   `json:"release_id,omitempty"`
	Image        string   `json:"image,omitempty"`
	StartedAt    string   `json:"started_at,omitempty"`
	RestartCount int64    `json:"restart_count"`
	MemoryBytes  int64    `json:"memory_bytes,omitempty"`
	CPUPercent   float64  `json:"cpu_percent,omitempty"`
	Error        string   `json:"error,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	ObservedAt   int64    `json:"observed_at"`
}

type Release struct {
	ID        string `json:"id"`
	AppID     string `json:"app_id"`
	Kind      string `json:"kind"`
	Image     string `json:"image,omitempty"`
	Digest    string `json:"digest,omitempty"`
	Version   string `json:"version,omitempty"`
	Notes     string `json:"notes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt int64  `json:"created_at"`
}

func (r Release) Runtime() string {
	if r.Kind == "static" {
		return "static"
	}
	return "container"
}

type Revision struct {
	AppID     string `json:"app_id"`
	Revision  int64  `json:"revision"`
	Spec      Spec   `json:"spec"`
	CreatedAt int64  `json:"created_at"`
}

type Snapshot struct {
	ID        string `json:"id"`
	AppID     string `json:"app_id"`
	Reason    string `json:"reason"`
	Revision  int64  `json:"revision,omitempty"`
	ReleaseID string `json:"release_id,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt int64  `json:"created_at"`
}

type Storage struct {
	AppID             string     `json:"app_id"`
	ContainerPath     string     `json:"container_path,omitempty"`
	HostPath          string     `json:"host_path"`
	DataBytes         int64      `json:"data_bytes"`
	SnapshotBytes     int64      `json:"snapshot_bytes"`
	SnapshotRetention int        `json:"snapshot_retention"`
	Snapshots         []Snapshot `json:"snapshots"`
}

type SecretInfo struct {
	Name      string `json:"name"`
	UpdatedAt int64  `json:"updated_at"`
}

type Job struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	AppID           string         `json:"app_id,omitempty"`
	Status          string         `json:"status"`
	Stage           string         `json:"stage"`
	Message         string         `json:"message"`
	Error           string         `json:"error,omitempty"`
	CancelRequested bool           `json:"cancel_requested"`
	Result          map[string]any `json:"result,omitempty"`
	CreatedAt       int64          `json:"created_at"`
	StartedAt       int64          `json:"started_at,omitempty"`
	FinishedAt      int64          `json:"finished_at,omitempty"`
}

func (j Job) Active() bool { return j.Status == "queued" || j.Status == "running" }

type JobEvent struct {
	ID        int64  `json:"id"`
	Level     string `json:"level"`
	Stage     string `json:"stage"`
	Message   string `json:"message"`
	CreatedAt int64  `json:"created_at"`
}
