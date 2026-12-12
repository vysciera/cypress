package web

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	d "cypress/internal/dendrophylax"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type envEntry struct {
	Name  string
	Value string
}

// parseEnvFile reads KEY=VALUE lines (optionally `export KEY=...`, quoted
// values, `#` comments). Later duplicates win.
func parseEnvFile(content string) ([]envEntry, error) {
	var out []envEntry
	index := map[string]int{}
	for number, raw := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || !envName.MatchString(name) {
			return nil, fmt.Errorf("line %d is not NAME=value", number+1)
		}
		value, err := envValue(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number+1, err)
		}
		if i, seen := index[name]; seen {
			out[i].Value = value
			continue
		}
		index[name] = len(out)
		out = append(out, envEntry{Name: name, Value: value})
	}
	return out, nil
}

func envValue(raw string) (string, error) {
	if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') {
		quote := raw[0]
		end := strings.LastIndexByte(raw, quote)
		if end == 0 {
			return "", fmt.Errorf("unterminated quote")
		}
		inner := raw[1:end]
		if quote == '"' {
			inner = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(inner)
		}
		return inner, nil
	}
	if i := strings.Index(raw, " #"); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	return raw, nil
}

func likelySecret(name string) bool {
	upper := strings.ToUpper(name)
	for _, word := range []string{"SECRET", "PASSWORD", "PASSWD", "TOKEN", "CREDENTIAL", "PRIVATE_KEY"} {
		if strings.Contains(upper, word) {
			return true
		}
	}
	return upper == "API_KEY" || strings.HasSuffix(upper, "_API_KEY")
}

func quoteEnv(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\"'#\\\n$`") {
		return value
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(value) + `"`
}

// exportEnvFile writes variables; secrets appear as comments, never values.
func exportEnvFile(service d.Service) string {
	var b strings.Builder
	b.WriteString("# exported by cypress; secret values are not included\n")
	env := append([]d.EnvVar(nil), service.Env...)
	sort.Slice(env, func(i, j int) bool { return env[i].Name < env[j].Name })
	for _, v := range env {
		fmt.Fprintf(&b, "%s=%s\n", v.Name, quoteEnv(v.Value))
	}
	for _, name := range service.SecretEnv {
		fmt.Fprintf(&b, "# %s=<secret>\n", name)
	}
	for _, name := range service.Secrets {
		fmt.Fprintf(&b, "# %s_FILE=/run/secrets/%s (secret file)\n", name, strings.ToLower(name))
	}
	return b.String()
}
