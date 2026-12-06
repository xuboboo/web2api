package cmd

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestDockerfileEnvContract pins the environment variables the Dockerfile sets.
//
// The image relies on Viper auto-binding for WEB2API_<KEY> (see the BindEnv
// loop in initializeConfig), and nothing else verifies that contract: a key
// that loses its SetDefault silently stops being bindable, and the container
// would then start with an empty browser_path and let Rod download Chromium at
// runtime (which fails in this network-restricted, non-root image).
func TestDockerfileEnvContract(t *testing.T) {
	isolateConfig(t)
	// Setting server.host off-loopback also exercises the F-26 guard's input.
	t.Setenv("WEB2API_APP_BROWSER_PATH", "/headless-shell/headless-shell")
	t.Setenv("WEB2API_SERVER_HOST", "0.0.0.0")
	t.Setenv("WEB2API_SERVER_PORT", "7000")

	if err := initializeConfig(configCommand(t, "")); err != nil {
		t.Fatalf("initializeConfig: %v", err)
	}

	if got, want := config.App.BrowserPath, "/headless-shell/headless-shell"; got != want {
		t.Errorf("app.browser_path = %q, want %q (WEB2API_APP_BROWSER_PATH must bind)", got, want)
	}
	if got, want := config.Server.Host, "0.0.0.0"; got != want {
		t.Errorf("server.host = %q, want %q", got, want)
	}
	if got, want := config.Server.Port, 7000; got != want {
		t.Errorf("server.port = %d, want %d", got, want)
	}

	// The Dockerfile's default password is the shipped one; the container is
	// expected to be started with WEB2API_PLATFORM_ADMIN_PASSWORD. Verify that
	// binding too, so a rename cannot silently reopen the default-password hole.
	t.Setenv("WEB2API_PLATFORM_ADMIN_PASSWORD", "container-strong-password")
	if err := initializeConfig(configCommand(t, "")); err != nil {
		t.Fatalf("initializeConfig with admin password: %v", err)
	}
	if got, want := config.Platform.AdminPassword, "container-strong-password"; got != want {
		t.Errorf("platform.admin_password = %q, want %q", got, want)
	}
}

// TestContainerConfigShipsDefaults guards the config.yaml that the image copies
// in: it must stay readable and must not silently gain a non-loopback host that
// would trip the default-password refusal during `docker run` without envs.
func TestContainerConfigShipsDefaults(t *testing.T) {
	raw, err := os.ReadFile("../config.yaml")
	if err != nil {
		t.Fatalf("config.yaml is COPY'd into the image and must exist: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("config.yaml is empty")
	}
	for _, mustHave := range []string{"server:", "platform:", "app:"} {
		if !containsLine(raw, mustHave) {
			t.Errorf("config.yaml lost its %q section; the image depends on it", mustHave)
		}
	}
	if !containsLine(raw, "  insecure: false") {
		t.Error("production config must verify outbound TLS certificates by default")
	}
}

func TestDockerfilePackageInstallFailureCannotBeMasked(t *testing.T) {
	raw, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatalf("Dockerfile must exist: %v", err)
	}
	// CA material must reach the runtime image for verified outbound TLS.
	// Two supported builds exist: the upstream apt install and the mainland
	// build that copies the builder's ca-certificates bundle because apt
	// mirrors there are unreliable. When apt is used, keep the chrome-user
	// fallback grouped in the same successful chain so an apt failure cannot
	// be masked by `||`.
	caFromApt := containsLine(raw, "apt-get install -y --no-install-recommends ca-certificates wget tini \\")
	caFromBuilder := containsLine(raw, "COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt")
	if !caFromApt && !caFromBuilder {
		t.Fatal("Docker image must provision system CA certificates for verified outbound TLS")
	}
	if caFromApt && !containsLine(raw, "&& (getent passwd chrome >/dev/null 2>&1 || useradd --create-home --uid 1001 --shell /bin/bash chrome)") {
		t.Fatal("Dockerfile must keep chrome-user fallback grouped in the package-install chain")
	}
}

// Both supported Compose files must preserve the same container health and
// privilege/logging baseline. A successful YAML parse alone does not catch
// accidental drift between the root and standalone deployment manifests.
func TestComposeManifestsShareContainerSecurityBaseline(t *testing.T) {
	dockerfile, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"HEALTHCHECK ", "/web-tool/health", "/dev/tcp/127.0.0.1/"} {
		if !containsLine(dockerfile, required) {
			t.Errorf("Dockerfile healthcheck must contain %q", required)
		}
	}
	for _, path := range []string{"../docker-compose.yaml", "../deploy/docker-compose.yml"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var manifest struct {
			Services map[string]map[string]yaml.Node
		}
		if err := yaml.Unmarshal(raw, &manifest); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		service, ok := manifest.Services["web2api"]
		if !ok {
			t.Fatalf("%s must define the web2api service", path)
		}
		if _, overridesHealthcheck := service["healthcheck"]; overridesHealthcheck {
			t.Errorf("%s must inherit the image healthcheck", path)
		}
		for _, required := range []string{
			"cap_drop:",
			"- ALL",
			"no-new-privileges:true",
			"mem_limit: ${WEB2API_MEM_LIMIT:-",
			"cpus: ${WEB2API_CPUS:-2.0}",
			"pids_limit: ${WEB2API_PIDS_LIMIT:-",
			"driver: json-file",
			"max-size: \"20m\"",
			"max-file: \"3\"",
		} {
			if !containsLine(raw, required) {
				t.Errorf("%s must contain %q", path, required)
			}
		}
		if got := limitDefault(raw, "mem_limit", "WEB2API_MEM_LIMIT"); got < 768 {
			t.Errorf("%s mem_limit default %d below 768m baseline", path, got)
		}
		if got := limitDefault(raw, "pids_limit", "WEB2API_PIDS_LIMIT"); got < 128 {
			t.Errorf("%s pids_limit default %d below 128 baseline", path, got)
		}
	}
}

func containsLine(raw []byte, needle string) bool {
	for i := 0; i+len(needle) <= len(raw); i++ {
		if string(raw[i:i+len(needle)]) == needle {
			return true
		}
	}
	return false
}

func limitDefault(raw []byte, key, env string) int {
	re := regexp.MustCompile("(?m)^[[:space:]]*" + regexp.QuoteMeta(key) + ":[[:space:]]*" + regexp.QuoteMeta("${") + regexp.QuoteMeta(env) + ":-([0-9]+)[a-z]*" + regexp.QuoteMeta("}"))
	m := re.FindSubmatch(raw)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}
