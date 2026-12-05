package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// The adapters that declare inventory, by directory, with their executable.
var inventoryAdapters = map[string]string{
	"homebrew": "ctx-homebrew",
	"nvm":      "ctx-nvm",
	"python":   "ctx-python",
	"xcode":    "ctx-xcode",
	"android":  "ctx-android",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// shells are the POSIX shells an adapter is run under: sh, and dash where it
// is installed, since sh is bash on a Mac and dash on many Linux systems.
func shells() []string {
	list := []string{"sh"}
	if path, err := exec.LookPath("dash"); err == nil {
		list = append(list, path)
	}
	return list
}

// runOperation runs one adapter operation as CTX would (no input, within the
// contract's time limit) and returns its standard output.
func runOperation(t *testing.T, shell, adapter string, env []string, args ...string) []byte {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX adapters do not run on Windows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	script := filepath.Join(repoRoot(t), adapter, inventoryAdapters[adapter])
	command := exec.CommandContext(ctx, shell, append([]string{script}, args...)...)
	command.Env = env
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("%s %s %v: %v\n%s", shell, adapter, args, err, stderr.String())
	}
	return stdout.Bytes()
}

// inventory runs `inventory` and holds the report to the contract.
func inventory(t *testing.T, shell, adapter string, env []string) Report {
	t.Helper()
	out := runOperation(t, shell, adapter, env, "inventory")
	report, err := Decode(out)
	if err != nil {
		t.Fatalf("%s %s inventory: %v\n%.2000s", shell, adapter, err, out)
	}
	checkAttributes(t, report)
	return report
}

// An attribute never holds a credential: no key names one.
func checkAttributes(t *testing.T, report Report) {
	t.Helper()
	for _, installation := range report.Installations {
		var attributes map[string]any
		if len(installation.Attributes) > 0 {
			if err := json.Unmarshal(installation.Attributes, &attributes); err != nil {
				t.Fatal(err)
			}
		}
		for key := range attributes {
			lower := strings.ToLower(key)
			for _, word := range []string{"token", "password", "secret", "credential", "auth"} {
				if strings.Contains(lower, word) {
					t.Errorf("%s: attribute %s may hold a credential", installation.ID, key)
				}
			}
		}
	}
}

func attributes(t *testing.T, installation Installation) map[string]any {
	t.Helper()
	values := map[string]any{}
	if len(installation.Attributes) > 0 {
		if err := json.Unmarshal(installation.Attributes, &values); err != nil {
			t.Fatal(err)
		}
	}
	return values
}

func scopeByID(report Report, id string) (Scope, bool) {
	for _, scope := range report.Scopes {
		if scope.ID == id {
			return scope, true
		}
	}
	return Scope{}, false
}

func installationsIn(report Report, scope string) map[string]Installation {
	found := map[string]Installation{}
	for _, installation := range report.Installations {
		if installation.Scope == scope {
			found[installation.ID] = installation
		}
	}
	return found
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Every adapter's report holds to the contract on this machine, under each shell.
func TestInventoryReportsHoldToTheContract(t *testing.T) {
	for adapter := range inventoryAdapters {
		for _, shell := range shells() {
			t.Run(adapter+"/"+filepath.Base(shell), func(t *testing.T) {
				report := inventory(t, shell, adapter, os.Environ())
				t.Logf("%d scopes, %d installations", len(report.Scopes), len(report.Installations))
			})
		}
	}
}

// Every adapter that declares inventory says so in its manifest and takes the
// installer role.
func TestManifestsDeclareInventory(t *testing.T) {
	for adapter := range inventoryAdapters {
		t.Run(adapter, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(repoRoot(t), adapter, "ext.json"))
			if err != nil {
				t.Fatal(err)
			}
			var manifest struct {
				Artifacts []struct {
					Path string `json:"path"`
				} `json:"artifacts"`
				Metadata struct {
					Adapter struct {
						Role         []string `json:"role"`
						ProgramRoots string   `json:"program_roots"`
						Stability    string   `json:"stability"`
					} `json:"ctx.adapter/v1"`
				} `json:"metadata"`
				Contracts []struct {
					Operations []struct {
						Name string `json:"name"`
					} `json:"operations"`
				} `json:"contracts"`
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			declares := false
			for _, contract := range manifest.Contracts {
				for _, operation := range contract.Operations {
					declares = declares || operation.Name == "inventory"
				}
			}
			if !declares {
				t.Error("inventory is not declared")
			}
			installer := false
			for _, role := range manifest.Metadata.Adapter.Role {
				installer = installer || role == "installer"
			}
			if !installer {
				t.Error("the installer role is missing")
			}
			if manifest.Metadata.Adapter.Stability != "stable" {
				t.Error("a first-class installer declares stability stable")
			}
			if manifest.Metadata.Adapter.ProgramRoots != "" {
				t.Error("an adapter with an executable is not declarative")
			}
			for _, artifact := range manifest.Artifacts {
				info, err := os.Stat(filepath.Join(repoRoot(t), adapter, artifact.Path))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasSuffix(artifact.Path, ".ps1") && info.Mode()&0o111 == 0 {
					t.Errorf("%s is not executable", artifact.Path)
				}
			}
		})
	}
}

// The report emitter is copied into every adapter; the copies stay identical.
func TestEmitterCopiesMatch(t *testing.T) {
	for _, suffix := range []string{"", ".ps1"} {
		var first, firstName string
		for adapter, executable := range inventoryAdapters {
			data, err := os.ReadFile(filepath.Join(repoRoot(t), adapter, executable+suffix))
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			begin := strings.Index(text, "# BEGIN inventory emitter")
			end := strings.Index(text, "# END inventory emitter")
			if begin < 0 || end < begin {
				t.Fatalf("%s%s has no emitter block", executable, suffix)
			}
			block := text[begin:end]
			if first == "" {
				first, firstName = block, executable+suffix
			} else if block != first {
				t.Errorf("the emitter in %s%s differs from the one in %s", executable, suffix, firstName)
			}
		}
	}
}

// nvm and xcode stopped being declarative: their programs operation answers
// what the program roots used to.
func TestProgramsDocuments(t *testing.T) {
	for _, adapter := range []string{"nvm", "xcode"} {
		t.Run(adapter, func(t *testing.T) {
			out := runOperation(t, "sh", adapter, os.Environ(), "programs", "node", "npm", "git", "clang", "xcodebuild", "bad/name")
			decoder := json.NewDecoder(bytes.NewReader(out))
			decoder.DisallowUnknownFields()
			var document struct {
				Version  int `json:"version"`
				Programs []struct {
					Name       string         `json:"name"`
					Path       string         `json:"path"`
					Version    string         `json:"version,omitempty"`
					Attributes map[string]any `json:"attributes,omitempty"`
				} `json:"programs"`
			}
			if err := decoder.Decode(&document); err != nil || document.Version != 1 {
				t.Fatalf("programs document %v: %s", err, out)
			}
			for _, program := range document.Programs {
				if program.Name == "bad/name" || !filepath.IsAbs(program.Path) || filepath.Base(program.Path) != program.Name {
					t.Errorf("program %+v", program)
				}
				if info, err := os.Stat(program.Path); err != nil || info.Mode()&0o111 == 0 {
					t.Errorf("%s is not an executable", program.Path)
				}
			}
		})
	}
}

// environment returns os.Environ with the given variables replaced, and those
// given an empty value removed.
func environment(overrides map[string]string) []string {
	var env []string
	for _, entry := range os.Environ() {
		name := entry[:strings.Index(entry, "=")]
		if _, replaced := overrides[name]; !replaced {
			env = append(env, entry)
		}
	}
	for name, value := range overrides {
		if value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}
