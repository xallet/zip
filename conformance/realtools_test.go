package conformance

// These tests compare each adapter's report with what the installer's own tool
// says on this machine. A test whose tool is not installed is skipped.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func toolOutput(t *testing.T, env []string, name string, args ...string) []byte {
	t.Helper()
	command := exec.Command(name, args...)
	if env != nil {
		command.Env = env
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		t.Skipf("%s %v: %v %s", name, args, err, stderr.String())
	}
	return out
}

func TestHomebrewMatchesBrew(t *testing.T) {
	brew, err := exec.LookPath("brew")
	if err != nil {
		t.Skip("Homebrew is not installed")
	}
	env := environment(map[string]string{"HOMEBREW_NO_AUTO_UPDATE": "1", "HOMEBREW_NO_ANALYTICS": "1", "HOMEBREW_NO_ENV_HINTS": "1"})
	prefix := strings.TrimSpace(string(toolOutput(t, env, brew, "--prefix")))
	report := inventory(t, "sh", "homebrew", os.Environ())
	scope, ok := scopeByID(report, prefix)
	if !ok {
		t.Fatalf("no scope for %s in %+v", prefix, report.Scopes)
	}
	if scope.Coverage.State != "complete" || scope.Kind != "system" || scope.Location != prefix {
		t.Fatalf("scope %+v", scope)
	}
	listed := installationsIn(report, prefix)

	var info struct {
		Formulae []struct {
			Name      string  `json:"name"`
			Tap       string  `json:"tap"`
			LinkedKeg *string `json:"linked_keg"`
			Installed []struct {
				Version            string `json:"version"`
				InstalledOnRequest bool   `json:"installed_on_request"`
			} `json:"installed"`
		} `json:"formulae"`
		Casks []struct {
			Token     string `json:"token"`
			Tap       string `json:"tap"`
			Installed string `json:"installed"`
		} `json:"casks"`
	}
	if err := json.Unmarshal(toolOutput(t, env, brew, "info", "--json=v2", "--installed"), &info); err != nil {
		t.Fatal(err)
	}
	// brew list names every keg and cask; brew info leaves out those whose tap
	// is gone, so it checks the details of the rest.
	want := map[string]bool{}
	for _, name := range strings.Fields(string(toolOutput(t, env, brew, "list", "--formula", "-1"))) {
		want["formula/"+name] = true
	}
	for _, token := range strings.Fields(string(toolOutput(t, env, brew, "list", "--cask", "-1"))) {
		want["cask/"+token] = true
	}
	for _, formula := range info.Formulae {
		id := "formula/" + formula.Name
		got, ok := listed[id]
		if !ok {
			t.Errorf("brew lists formula %s; the inventory does not", formula.Name)
			continue
		}
		versions := map[string]bool{}
		requested := false
		for _, installed := range formula.Installed {
			versions[installed.Version] = true
			if installed.Version == got.Version {
				requested = installed.InstalledOnRequest
			}
		}
		if !versions[got.Version] {
			t.Errorf("%s: version %s, brew has %v", id, got.Version, formula.Installed)
		}
		if got.Provenance == nil || got.Provenance.Requested == nil || *got.Provenance.Requested != requested {
			t.Errorf("%s: requested %+v, brew says %v", id, got.Provenance, requested)
		}
		if formula.Tap != "" && (got.Provenance == nil || got.Provenance.Source != formula.Tap) {
			t.Errorf("%s: source %+v, brew says tap %s", id, got.Provenance, formula.Tap)
		}
		if linked := attributes(t, got)["linked"]; linked != (formula.LinkedKeg != nil) {
			t.Errorf("%s: linked %v, brew's linked keg %v", id, linked, formula.LinkedKeg)
		}
		for _, program := range got.Programs {
			if !strings.HasPrefix(program, filepath.Join(prefix, "Cellar", formula.Name)+"/") {
				t.Errorf("%s: program %s is outside its keg", id, program)
			}
		}
	}
	for _, cask := range info.Casks {
		id := "cask/" + cask.Token
		got, ok := listed[id]
		if !ok {
			t.Errorf("brew lists cask %s; the inventory does not", cask.Token)
			continue
		}
		if got.Version != cask.Installed {
			t.Errorf("%s: version %s, brew has %s", id, got.Version, cask.Installed)
		}
	}
	for id := range listed {
		if !want[id] {
			t.Errorf("the inventory lists %s; brew does not", id)
		}
	}
	for id := range want {
		if strings.HasPrefix(id, "formula/") {
			// brew list also names a Cellar directory left with no keg in it.
			kegs, _ := filepath.Glob(filepath.Join(prefix, "Cellar", strings.TrimPrefix(id, "formula/"), "*"))
			if len(kegs) == 0 {
				continue
			}
		}
		if _, ok := listed[id]; !ok {
			t.Errorf("brew lists %s; the inventory does not", id)
		}
	}
}

func TestNvmMatchesNode(t *testing.T) {
	dir := os.Getenv("NVM_DIR")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".nvm")
	}
	versions, _ := filepath.Glob(filepath.Join(dir, "versions", "node", "v*"))
	if len(versions) == 0 {
		t.Skip("nvm has installed no Node.js version")
	}
	report := inventory(t, "sh", "nvm", os.Environ())
	if scope, ok := scopeByID(report, dir); !ok || scope.Kind != "user" || scope.Coverage.State != "complete" {
		t.Fatalf("nvm scope %+v", report.Scopes)
	}
	runtimes := installationsIn(report, dir)
	if len(runtimes) != len(versions) {
		t.Errorf("%d runtimes for %d versions: %v", len(runtimes), len(versions), sortedKeys(runtimes))
	}
	for _, home := range versions {
		bin := filepath.Join(home, "bin")
		version := strings.TrimPrefix(strings.TrimSpace(string(toolOutput(t, nil, filepath.Join(bin, "node"), "--version"))), "v")
		got, ok := runtimes["node/"+version]
		if !ok || got.Version != version || got.Package != "node" {
			t.Errorf("node %s: %+v", version, got)
		}
		// npm itself says which packages are global to this version.
		env := environment(map[string]string{"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"), "npm_config_prefix": home})
		var listing struct {
			Dependencies map[string]struct {
				Version string `json:"version"`
			} `json:"dependencies"`
		}
		npm := filepath.Join(bin, "npm")
		if _, err := os.Stat(npm); err != nil {
			continue
		}
		if err := json.Unmarshal(toolOutput(t, env, filepath.Join(bin, "node"), npm, "ls", "-g", "--depth=0", "--json"), &listing); err != nil {
			t.Fatal(err)
		}
		scopeID := filepath.Join(home, "lib", "node_modules")
		globals := installationsIn(report, scopeID)
		if scope, ok := scopeByID(report, scopeID); !ok || scope.Coverage.State != "complete" {
			t.Fatalf("no complete scope for %s", scopeID)
		}
		for name, dependency := range listing.Dependencies {
			got, ok := globals[name]
			if !ok {
				t.Errorf("npm lists %s in node %s; the inventory does not", name, version)
			} else if got.Version != dependency.Version {
				t.Errorf("%s: version %s, npm says %s", name, got.Version, dependency.Version)
			}
		}
		for name := range globals {
			if _, ok := listing.Dependencies[name]; !ok {
				t.Errorf("the inventory lists %s in node %s; npm does not", name, version)
			}
		}
		if npmRecord, ok := globals["npm"]; ok {
			want := filepath.Join(bin, "npm")
			found := false
			for _, program := range npmRecord.Programs {
				found = found || program == want
			}
			if !found {
				t.Errorf("npm's programs %v lack %s", npmRecord.Programs, want)
			}
		}
	}
}

// importlib.metadata is Python's own reader of installed distributions.
const readDistributions = `import importlib.metadata as m, json, re, sys
seen = {}
for d in m.distributions(path=[sys.argv[1]]):
    name = d.metadata["Name"]
    if name:
        seen.setdefault(re.sub(r"[-_.]+", "-", name).lower(), d.version)
print(json.dumps(seen))`

func TestPythonMatchesImportlibMetadata(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	toolOutput(t, nil, python, "-c", "import importlib.metadata")
	report := inventory(t, "sh", "python", os.Environ())
	purelib := strings.TrimSpace(string(toolOutput(t, nil, python, "-I", "-S", "-c", "import sysconfig; print(sysconfig.get_paths()['purelib'])")))
	if resolved, err := filepath.EvalSymlinks(purelib); err == nil {
		if _, ok := scopeByID(report, resolved); !ok && !strings.Contains(python, "/shims/") {
			if prefix := strings.TrimSpace(string(toolOutput(t, nil, python, "-c", "import sys; print(sys.prefix != sys.base_prefix)"))); prefix == "False" {
				t.Errorf("no scope for %s, the site directory of %s", resolved, python)
			}
		}
	}
	checked := 0
	for _, scope := range report.Scopes {
		if scope.Coverage.State != "complete" {
			continue
		}
		sites := []string{scope.ID}
		if scope.Kind == "environment" {
			sites, _ = filepath.Glob(filepath.Join(scope.ID, "lib", "python*", "site-packages"))
		}
		want := map[string]string{}
		for _, site := range sites {
			var found map[string]string
			if err := json.Unmarshal(toolOutput(t, nil, python, "-I", "-c", readDistributions, site), &found); err != nil {
				t.Fatal(err)
			}
			for name, version := range found {
				if _, ok := want[name]; !ok {
					want[name] = version
				}
			}
		}
		got := installationsIn(report, scope.ID)
		for name, version := range want {
			if record, ok := got[name]; !ok {
				t.Errorf("%s: importlib.metadata finds %s; the inventory does not", scope.ID, name)
			} else if record.Version != version {
				t.Errorf("%s: %s version %s, importlib.metadata says %s", scope.ID, name, record.Version, version)
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("%s: the inventory lists %s; importlib.metadata does not", scope.ID, name)
			}
		}
		checked++
	}
	t.Logf("checked %d scopes", checked)
}

func TestXcodeMatchesXcodeTools(t *testing.T) {
	if _, err := exec.LookPath("xcrun"); err != nil {
		t.Skip("not a Mac with developer tools")
	}
	report := inventory(t, "sh", "xcode", os.Environ())
	selected := strings.TrimSpace(string(toolOutput(t, nil, "xcode-select", "-p")))
	if strings.HasSuffix(selected, ".app/Contents/Developer") {
		app := strings.TrimSuffix(selected, "/Contents/Developer")
		got, ok := installationsIn(report, filepath.Dir(app))["xcode/"+filepath.Base(app)]
		if !ok {
			t.Fatalf("no installation for the selected Xcode %s", app)
		}
		if attributes(t, got)["selected"] != true {
			t.Errorf("%s is selected; the inventory says %v", app, attributes(t, got)["selected"])
		}
		out := string(toolOutput(t, nil, "xcodebuild", "-version"))
		if match := regexp.MustCompile(`(?m)^Xcode (\S+)\s*$`).FindStringSubmatch(out); match == nil || match[1] != got.Version {
			t.Errorf("xcodebuild says %q; the inventory says %s", out, got.Version)
		}
		if match := regexp.MustCompile(`(?m)^Build version (\S+)`).FindStringSubmatch(out); match == nil || attributes(t, got)["build"] != match[1] {
			t.Errorf("xcodebuild says %q; the inventory's build is %v", out, attributes(t, got)["build"])
		}
	}
	if _, err := os.Stat("/Library/Developer/CommandLineTools"); err == nil {
		out := string(toolOutput(t, nil, "pkgutil", "--pkg-info=com.apple.pkg.CLTools_Executables"))
		got := installationsIn(report, "/Library/Developer/CommandLineTools")["command-line-tools"]
		if !strings.Contains(out, "version: "+got.Version+"\n") || got.Version == "" {
			t.Errorf("pkgutil says %q; the inventory says %s", out, got.Version)
		}
	}
	var runtimes struct {
		Runtimes []struct {
			Identifier   string `json:"identifier"`
			BuildVersion string `json:"buildversion"`
			Version      string `json:"version"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(toolOutput(t, nil, "xcrun", "simctl", "list", "runtimes", "-j"), &runtimes); err != nil {
		t.Fatal(err)
	}
	listed := installationsIn(report, "/Library/Developer/CoreSimulator")
	for _, runtime := range runtimes.Runtimes {
		id := "runtime/" + runtime.Identifier + "/" + runtime.BuildVersion
		if got, ok := listed[id]; !ok {
			t.Errorf("simctl lists %s; the inventory does not (it has %v)", id, sortedKeys(listed))
		} else if got.Version != runtime.Version {
			t.Errorf("%s: version %s, simctl says %s", id, got.Version, runtime.Version)
		}
	}
}

func TestAndroidMatchesSdkmanager(t *testing.T) {
	root := os.Getenv("ANDROID_HOME")
	if root == "" {
		root = os.Getenv("ANDROID_SDK_ROOT")
	}
	if root == "" {
		root = filepath.Join(os.Getenv("HOME"), "Library", "Android", "sdk")
	}
	manager := filepath.Join(root, "cmdline-tools", "latest", "bin", "sdkmanager")
	if _, err := os.Stat(manager); err != nil {
		t.Skip("no Android SDK with its command-line tools")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	report := inventory(t, "sh", "android", os.Environ())
	if scope, ok := scopeByID(report, resolved); !ok || scope.Coverage.State != "complete" {
		t.Fatalf("no complete scope for %s: %+v", resolved, report.Scopes)
	}
	listed := installationsIn(report, resolved)
	want := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(toolOutput(t, nil, manager, "--sdk_root="+root, "--list_installed")))
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "|")
		if len(fields) < 4 {
			continue
		}
		path, version := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1])
		if path == "Path" || strings.HasPrefix(path, "---") {
			continue
		}
		want[path] = version
	}
	if len(want) == 0 {
		t.Skip("sdkmanager listed no packages")
	}
	for path, version := range want {
		if got, ok := listed[path]; !ok {
			t.Errorf("sdkmanager lists %s; the inventory does not", path)
		} else if got.Version != version {
			t.Errorf("%s: version %s, sdkmanager says %s", path, got.Version, version)
		}
	}
	for path := range listed {
		if _, ok := want[path]; !ok {
			t.Errorf("the inventory lists %s; sdkmanager does not", path)
		}
	}
}
