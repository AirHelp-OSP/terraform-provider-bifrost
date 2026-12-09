package e2e

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"golang.org/x/mod/semver"
)

// defaultBifrostImage is the latest tested release. CI also runs the suite
// against the oldest supported one by setting BIFROST_IMAGE.
const defaultBifrostImage = "maximhq/bifrost:v2.9.0@sha256:39bd5dd8eb9c827e23521d8814b7b620e68b6a85e5ba6c6f49f59180893870f5"

const (
	bifrostPort     = "8080/tcp"
	bifrostUsername = "admin"
	bifrostPassword = "TestPassword123!"
)

var bifrostConfig = fmt.Sprintf(`{
  "config_store": {"enabled": true, "type": "sqlite", "config": {"path": "./config.db"}},
  "governance": {"auth_config": {"admin_username": %q, "admin_password": %q, "is_enabled": true}}
}`, bifrostUsername, bifrostPassword)

// Shared state across all tests in the package: the Bifrost container's
// exposed URL and the path to a tofurc that routes our provider via
// dev_overrides to a locally built binary.
var (
	bifrostEndpoint string
	tofuRCPath      string
	// mcpServerURL is the test MCP server's URL as seen from Bifrost.
	mcpServerURL string
	bifrostImage = cmp.Or(os.Getenv("BIFROST_IMAGE"), defaultBifrostImage)
)

// requireBifrost skips t when the Bifrost image under test is older than
// minVersion (e.g. "v2.4.0"), for features that version introduced.
func requireBifrost(t *testing.T, minVersion string) {
	t.Helper()
	if !bifrostAtLeast(minVersion) {
		t.Skipf("needs Bifrost %s or later, running %s", minVersion, bifrostImage)
	}
}

// bifrostAtLeast reports whether the image tag is minVersion or later.
func bifrostAtLeast(minVersion string) bool {
	tag := strings.SplitN(bifrostImage, "@", 2)[0]
	tag = tag[strings.LastIndex(tag, ":")+1:]
	if !semver.IsValid(tag) {
		panic(fmt.Sprintf("cannot read a version from BIFROST_IMAGE %q", bifrostImage))
	}
	return semver.Compare(tag, minVersion) >= 0
}

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()

	providerDir, err := buildProvider(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build provider: %v\n", err)
		return 1
	}
	defer os.RemoveAll(providerDir)

	tofuRCPath, err = writeTofuRC(providerDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "write tofurc: %v\n", err)
		return 1
	}
	defer os.Remove(tofuRCPath)

	mcpPort, stopMCP, err := startMCPServer()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start mcp server: %v\n", err)
		return 1
	}
	defer stopMCP()
	mcpServerURL = fmt.Sprintf("http://%s:%d/mcp", testcontainers.HostInternal, mcpPort)

	container, err := startBifrost(ctx, mcpPort)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start bifrost: %v\n", err)
		return 1
	}
	defer func() { _ = container.Terminate(ctx) }()

	bifrostEndpoint, err = containerEndpoint(ctx, container)
	if err != nil {
		fmt.Fprintf(os.Stderr, "endpoint: %v\n", err)
		return 1
	}

	return m.Run()
}

// buildProvider compiles the provider and drops the binary in a fresh temp dir
// named so that dev_overrides can point at the directory.
func buildProvider(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "tpb-bin-*")
	if err != nil {
		return "", err
	}
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "terraform-provider-bifrost")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, ".")
	cmd.Dir = repoRoot
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("go build: %w", err)
	}
	return dir, nil
}

func writeTofuRC(providerDir string) (string, error) {
	f, err := os.CreateTemp("", "tofurc-*")
	if err != nil {
		return "", err
	}
	content := fmt.Sprintf(`provider_installation {
  dev_overrides {
    "registry.terraform.io/airhelp-osp/bifrost" = %q
  }
  direct {}
}
`, providerDir)
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return "", err
	}
	return f.Name(), f.Close()
}

func startBifrost(ctx context.Context, mcpPort int) (testcontainers.Container, error) {
	req := testcontainers.ContainerRequest{
		Image:           bifrostImage,
		ExposedPorts:    []string{bifrostPort},
		HostAccessPorts: []int{mcpPort},
		Env: map[string]string{
			"APP_PORT":  "8080",
			"APP_HOST":  "0.0.0.0",
			"LOG_LEVEL": "info",
		},
		// Bifrost v2.x locks the management API until an admin account exists;
		// seed it from config.json instead of going through the setup-token flow.
		Files: []testcontainers.ContainerFile{{
			Reader:            strings.NewReader(bifrostConfig),
			ContainerFilePath: "/app/data/config.json",
			FileMode:          0o644,
		}},
		WaitingFor: wait.ForHTTP("/health").
			WithPort(bifrostPort).
			WithStartupTimeout(90 * time.Second),
	}
	return testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
}

func containerEndpoint(ctx context.Context, c testcontainers.Container) (string, error) {
	host, err := c.Host(ctx)
	if err != nil {
		return "", err
	}
	port, err := c.MappedPort(ctx, bifrostPort)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s:%s", host, port.Port()), nil
}
