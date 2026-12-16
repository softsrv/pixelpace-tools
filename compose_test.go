// Guards for the two compose files. They read the files as written (before
// interpolation), so they need neither Docker nor any env file; `make config`
// runs docker compose's own validation on top.
package tools_test

import (
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	devFile  = "compose.development.yaml"
	prodFile = "compose.production.yaml"
)

type envFile struct {
	Path     string `yaml:"path"`
	Required *bool  `yaml:"required"`
}

type build struct {
	Context    string `yaml:"context"`
	Dockerfile string `yaml:"dockerfile"`
}

type service struct {
	Image       string             `yaml:"image"`
	Build       *build             `yaml:"build"`
	Command     []string           `yaml:"command"`
	EnvFile     []envFile          `yaml:"env_file"`
	Environment map[string]string  `yaml:"environment"`
	Ports       []string           `yaml:"ports"`
	Volumes     []string           `yaml:"volumes"`
	DependsOn   map[string]depends `yaml:"depends_on"`
	Configs     []struct {
		Source string `yaml:"source"`
		Target string `yaml:"target"`
	} `yaml:"configs"`
	Logging *struct {
		Driver  string            `yaml:"driver"`
		Options map[string]string `yaml:"options"`
	} `yaml:"logging"`
}

type depends struct {
	Condition string `yaml:"condition"`
}

type compose struct {
	Name     string             `yaml:"name"`
	Services map[string]service `yaml:"services"`
	Configs  map[string]struct {
		File    string `yaml:"file"`
		Content string `yaml:"content"`
	} `yaml:"configs"`
}

// load parses a compose file. depends_on in list form (- web) is normalised to
// the map form with an empty condition.
func load(t *testing.T, path string) (compose, string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(b, &root); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	normaliseDependsOn(&root)
	var c compose
	if err := root.Decode(&c); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if len(c.Services) == 0 {
		t.Fatalf("%s declares no services", path)
	}
	return c, string(b)
}

func normaliseDependsOn(n *yaml.Node) {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Value == "depends_on" && v.Kind == yaml.SequenceNode {
				m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				for _, item := range v.Content {
					m.Content = append(m.Content,
						&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: item.Value},
						&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
				}
				n.Content[i+1] = m
			}
		}
	}
	for _, c := range n.Content {
		normaliseDependsOn(c)
	}
}

func names(c compose) []string {
	out := make([]string, 0, len(c.Services))
	for n := range c.Services {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// loopbackPort matches a published port bound to 127.0.0.1 only.
var loopbackPort = regexp.MustCompile(`^127\.0\.0\.1:[0-9]+:[0-9]+(/(tcp|udp))?$`)

func requireDependsOn(t *testing.T, c compose, svc, on, condition string) {
	t.Helper()
	d, ok := c.Services[svc].DependsOn[on]
	if !ok {
		t.Errorf("%s does not depend on %s", svc, on)
		return
	}
	if d.Condition != condition {
		t.Errorf("%s depends on %s with condition %q, want %q", svc, on, d.Condition, condition)
	}
}

func requireEnvFiles(t *testing.T, file, svc string, s service, want []envFile) {
	t.Helper()
	if len(s.EnvFile) != len(want) {
		t.Errorf("%s: %s env_file = %+v, want %d entries", file, svc, s.EnvFile, len(want))
		return
	}
	for i, w := range want {
		g := s.EnvFile[i]
		if g.Path != w.Path || g.Required == nil || *g.Required != *w.Required {
			t.Errorf("%s: %s env_file[%d] = {%s required=%v}, want {%s required=%v}",
				file, svc, i, g.Path, g.Required, w.Path, *w.Required)
		}
	}
}

var (
	yes = true
	no  = false
)

// ── Development ────────────────────────────────────────────────────────────

func TestDevelopmentStack(t *testing.T) {
	c, _ := load(t, devFile)

	if c.Name != "pixelpace-dev" {
		t.Errorf("project name %q, want pixelpace-dev (kept apart from production volumes)", c.Name)
	}
	for _, want := range []string{"web", "api", "migrate", "postgres", "valkey", "smtp4dev"} {
		if _, ok := c.Services[want]; !ok {
			t.Errorf("service %q missing", want)
		}
	}

	envFiles := []envFile{{".env.development", &yes}, {".env.development.local", &no}}
	for _, name := range []string{"web", "api", "migrate", "postgres"} {
		requireEnvFiles(t, devFile, name, c.Services[name], envFiles)
	}

	for _, name := range names(c) {
		for _, p := range c.Services[name].Ports {
			if !loopbackPort.MatchString(p) {
				t.Errorf("%s publishes %q; development ports must be bound to 127.0.0.1", name, p)
			}
		}
	}

	// web and api build from their checkouts with the live-reload image and
	// run the mounted source.
	for name, repo := range map[string]string{"web": "../pixelpace-web", "api": "../pixelpace-api"} {
		s := c.Services[name]
		if s.Build == nil || s.Build.Context != repo || s.Build.Dockerfile != "Dockerfile.dev" {
			t.Errorf("%s build = %+v, want context %s with Dockerfile.dev", name, s.Build, repo)
		}
		if !slices.Contains(s.Volumes, repo+":/src") {
			t.Errorf("%s does not mount %s at /src: %v", name, repo, s.Volumes)
		}
	}

	requireDependsOn(t, c, "api", "migrate", "service_completed_successfully")
	requireDependsOn(t, c, "api", "valkey", "service_healthy")
	requireDependsOn(t, c, "api", "smtp4dev", "service_started")
	requireDependsOn(t, c, "migrate", "postgres", "service_healthy")
	// migrate is the API's own subcommand, run from the checkout.
	m := c.Services["migrate"]
	if m.Build == nil || m.Build.Context != "../pixelpace-api" || m.Build.Dockerfile != "Dockerfile.dev" {
		t.Errorf("migrate build = %+v, want the API checkout's Dockerfile.dev", m.Build)
	}
	if !slices.Contains(m.Volumes, "../pixelpace-api:/src") {
		t.Errorf("migrate does not mount the API checkout at /src: %v", m.Volumes)
	}
	if want := []string{"go", "run", "./cmd/api", "migrate", "up"}; !slices.Equal(m.Command, want) {
		t.Errorf("migrate command = %q, want %q", m.Command, want)
	}
	if len(c.Services["web"].DependsOn) != 0 {
		t.Errorf("web depends on %v; it must start (and serve pages) without the API", c.Services["web"].DependsOn)
	}

	for name, file := range map[string]string{"postgresql.conf": "./postgres/postgresql.conf", "valkey.conf": "./valkey/valkey.conf"} {
		if got := c.Configs[name].File; got != file {
			t.Errorf("config %s file = %q, want %q", name, got, file)
		}
	}

	env := readFile(t, ".env.development")
	for _, want := range []string{"SMTP_HOST=smtp4dev", "VALKEY_ADDR=valkey:6379", "@postgres:5432/", "API_HEALTH_URL=http://api:8081/health"} {
		if !strings.Contains(env, want) {
			t.Errorf(".env.development lacks %q", want)
		}
	}
}

// ── Production ─────────────────────────────────────────────────────────────

// The only interpolation the production file may use: optional image-tag
// overrides from the shell. Everything else comes from .env.production at
// run time, inside the containers.
var allowedInterpolation = []string{"${PIXELPACE_WEB_TAG:-latest}", "${PIXELPACE_API_TAG:-latest}"}

func TestProductionNoInterpolation(t *testing.T) {
	_, raw := load(t, prodFile)
	s := strings.ReplaceAll(raw, "$$", "")
	for _, a := range allowedInterpolation {
		s = strings.ReplaceAll(s, a, "")
	}
	for i, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "$") && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			t.Errorf("%s line %d interpolates: %q (compose reads that from the shell, not .env.production; escape with $$)", prodFile, i+1, line)
		}
	}
}

func TestProductionStack(t *testing.T) {
	c, _ := load(t, prodFile)

	if c.Name != "pixelpace" {
		t.Errorf("project name %q, want pixelpace", c.Name)
	}
	want := []string{"api", "backup", "caddy", "logs", "migrate", "postgres", "valkey", "web"}
	if got := names(c); !slices.Equal(got, want) {
		t.Errorf("services = %v, want %v", got, want)
	}

	images := map[string]string{
		"web":     "trriplejay/pixelpace-web:${PIXELPACE_WEB_TAG:-latest}",
		"api":     "trriplejay/pixelpace-api:${PIXELPACE_API_TAG:-latest}",
		"migrate": "trriplejay/pixelpace-api:${PIXELPACE_API_TAG:-latest}",
		"backup":  "trriplejay/pixelpace-backup:latest",
	}
	for _, name := range names(c) {
		s := c.Services[name]
		if s.Build != nil {
			t.Errorf("%s builds; production runs published images only", name)
		}
		if s.Image == "" {
			t.Errorf("%s has no image", name)
		}
		if strings.Contains(s.Image, "smtp4dev") {
			t.Errorf("%s runs smtp4dev in production", name)
		}
		if w, ok := images[name]; ok && s.Image != w {
			t.Errorf("%s image = %q, want %q", name, s.Image, w)
		}
	}

	// Only Caddy is public; the log forwarder listens on loopback for the
	// Docker daemon; nothing else publishes a port.
	ports := map[string][]string{
		"caddy": {"80:80", "443:443", "443:443/udp"},
		"logs":  {"127.0.0.1:24224:24224"},
	}
	for _, name := range names(c) {
		if got := c.Services[name].Ports; !slices.Equal(got, ports[name]) {
			t.Errorf("%s ports = %v, want %v", name, got, ports[name])
		}
	}

	envFiles := []envFile{{".env.production", &yes}}
	for _, name := range []string{"caddy", "web", "api", "migrate", "postgres", "backup", "logs"} {
		requireEnvFiles(t, prodFile, name, c.Services[name], envFiles)
	}
	facts := map[string]map[string]string{
		"web": {"APP_ENV": "production", "PORT": "8080", "API_HEALTH_URL": "http://api:8081/health"},
		"api": {"APP_ENV": "production", "PORT": "8081", "VALKEY_ADDR": "valkey:6379", "TRUSTED_PROXY_COUNT": "1"},
	}
	for name, kv := range facts {
		for k, v := range kv {
			if got := c.Services[name].Environment[k]; got != v {
				t.Errorf("%s %s = %q, want %q", name, k, got, v)
			}
		}
	}

	requireDependsOn(t, c, "api", "migrate", "service_completed_successfully")
	requireDependsOn(t, c, "migrate", "postgres", "service_healthy")
	// migrate runs the API image itself, so the migrations always match the
	// API version that starts after it.
	m := c.Services["migrate"]
	if m.Image != c.Services["api"].Image {
		t.Errorf("migrate image %q differs from api image %q", m.Image, c.Services["api"].Image)
	}
	if want := []string{"migrate", "up"}; !slices.Equal(m.Command, want) {
		t.Errorf("migrate command = %q, want %q", m.Command, want)
	}
	if got, ok := m.Environment["CONFIG_FILE"]; !ok || got != "" {
		t.Errorf("migrate CONFIG_FILE = %q (set %v), want empty: configured from .env.production alone", got, ok)
	}
	if _, ok := c.Services["web"].DependsOn["api"]; ok {
		t.Error("web depends on api; it must serve pages while the API is down")
	}
}

func TestProductionLogging(t *testing.T) {
	c, _ := load(t, prodFile)
	for _, name := range names(c) {
		l := c.Services[name].Logging
		if l == nil {
			t.Errorf("%s has no logging setting", name)
			continue
		}
		if name == "logs" {
			// The forwarder can't ship its own output to itself.
			if l.Driver == "fluentd" {
				t.Error("logs ships its own output to itself")
			}
			continue
		}
		if l.Driver != "fluentd" {
			t.Errorf("%s logging driver %q, want fluentd", name, l.Driver)
		}
		if got := l.Options["fluentd-address"]; got != "127.0.0.1:24224" {
			t.Errorf("%s fluentd-address %q, want 127.0.0.1:24224", name, got)
		}
		if got := l.Options["fluentd-async"]; got != "true" {
			t.Errorf("%s fluentd-async %q, want true (start and run while the forwarder is down)", name, got)
		}
		if !strings.Contains(l.Options["tag"], "{{.Name}}") {
			t.Errorf("%s tag %q must name the container with {{.Name}}", name, l.Options["tag"])
		}
	}

	fb := c.Configs["fluent-bit.conf"].Content
	for _, want := range []string{
		"Name         forward", "Port         24224",
		"Name                syslog", "Mode                udp",
		"$${PIXELPACE_SYSLOG_HOST}", "$${PIXELPACE_SYSLOG_PORT}",
	} {
		if !strings.Contains(fb, want) {
			t.Errorf("fluent-bit.conf lacks %q", want)
		}
	}
}

// The production file carries the backing services' configuration inline so
// a server needs no other files; it must stay identical to the files the
// development stack mounts.
func TestProductionConfigsMatchRepo(t *testing.T) {
	c, _ := load(t, prodFile)
	for name, file := range map[string]string{"postgresql.conf": "postgres/postgresql.conf", "valkey.conf": "valkey/valkey.conf"} {
		if got, want := c.Configs[name].Content, readFile(t, file); got != want {
			t.Errorf("inline config %s differs from %s; copy the file into %s", name, file, prodFile)
		}
	}
	// Read before interpolation, so $$ is still escaped ($$ → $ for Caddy).
	caddy := c.Configs["Caddyfile"].Content
	for _, want := range []string{"{$$WEB_BASE_URL} {", "reverse_proxy web:8080", "{$$API_BASE_URL} {", "reverse_proxy api:8081"} {
		if !strings.Contains(caddy, want) {
			t.Errorf("Caddyfile lacks %q", want)
		}
	}
}

// Every setting the production stack reads from .env.production has a line in
// the example, and the real file stays out of git.
func TestProductionEnvExample(t *testing.T) {
	ex := readFile(t, ".env.production.example")
	for _, k := range []string{
		"WEB_BASE_URL", "API_BASE_URL", "POSTGRES_PASSWORD", "DATABASE_URL", "JWT_SECRET",
		"SMTP_HOST", "SMTP_PORT", "SMTP_FROM_EMAIL", "PIXELPACE_SYSLOG_HOST", "PIXELPACE_SYSLOG_PORT",
		"BACKUP_S3_BUCKET",
	} {
		if !regexp.MustCompile(`(?m)^` + k + `=`).MatchString(ex) {
			t.Errorf(".env.production.example has no %s= line", k)
		}
	}
	gi := strings.Split(readFile(t, ".gitignore"), "\n")
	for _, want := range []string{".env.production", ".env.development.local", "backups/"} {
		if !slices.Contains(gi, want) {
			t.Errorf(".gitignore lacks %s", want)
		}
	}
}
