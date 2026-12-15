// Package buildutil provides shared helpers for native build generators.
package buildutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"portrait/internal/buildinfo"
)

type Config struct {
	Root     string
	Wails    string
	Output   string
	AppID    string
	AppGroup string
	Version  string
	Build    string
}

type Module struct {
	Dir     string
	Version string
}

func FindRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		data, readErr := os.ReadFile(filepath.Join(dir, "go.mod"))
		if readErr == nil && strings.HasPrefix(string(data), "module portrait\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this generator inside the Portrait repository")
		}
		dir = parent
	}
}

func LookupModule(root, name string) (Module, error) {
	var module Module
	command := exec.Command("go", "list", "-m", "-json", name)
	command.Dir = root
	data, err := command.Output()
	if err != nil {
		return module, fmt.Errorf("locate %s: %w", name, err)
	}
	if err = json.Unmarshal(data, &module); err != nil {
		return module, err
	}
	if module.Dir == "" {
		return module, fmt.Errorf("%s is not downloaded; run go mod download", name)
	}
	return module, nil
}

func Env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func Load(platform string) (Config, error) {
	var config Config
	root, err := FindRoot()
	if err != nil {
		return config, err
	}
	module, err := LookupModule(root, "github.com/wailsapp/wails/v3")
	if err != nil {
		return config, err
	}
	build := os.Getenv("PORTRAIT_BUILD")
	if build == "" {
		command := exec.Command("git", "rev-list", "--count", "HEAD")
		command.Dir = root
		data, err := command.Output()
		if err != nil {
			return config, fmt.Errorf("read build number: %w", err)
		}
		build = strings.TrimSpace(string(data))
	}
	number, err := strconv.ParseUint(build, 10, 32)
	if err != nil || number == 0 || number > 2100000000 {
		return config, errors.New("PORTRAIT_BUILD must be an integer between 1 and 2100000000")
	}
	appID := Env("PORTRAIT_APP_ID", "io.portrait.mesh")
	config = Config{
		Root: root, Wails: filepath.Join(module.Dir, "internal", "commands", "build_assets"),
		Output: filepath.Join(root, "build", platform, "generated"),
		AppID:  appID, AppGroup: Env("PORTRAIT_APP_GROUP", "group."+appID),
		Version: Env("PORTRAIT_SHORT_VERSION", Env("PORTRAIT_VERSION", buildinfo.Version)),
		Build:   strconv.FormatUint(number, 10),
	}
	return config, nil
}

func (c Config) Initialize(platform string) error {
	// Exclude upstream Go helper programs from the root module's ./... checks.
	return WriteFile(filepath.Join(c.Output, "go.mod"), []byte("module portrait.generated."+platform+"\n"), 0644)
}
