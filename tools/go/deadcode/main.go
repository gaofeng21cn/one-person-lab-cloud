// Command deadcode audits Cloud owner packages with Go's Rapid Type Analysis
// analyzer. From the repository root, run npm run audit:go:deadcode.
//
// All tracked module packages supply roots, including test binaries. Findings
// are limited to owner implementations under services and apps/console-bff.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	servicesPrefix   = "opl-cloud/services/"
	consoleBFFPrefix = "opl-cloud/apps/console-bff"
	contractsPrefix  = "opl-cloud/packages/contracts/go"
)

type deadcodePackage struct {
	Name  string             `json:"Name"`
	Path  string             `json:"Path"`
	Funcs []deadcodeFunction `json:"Funcs"`
}

type deadcodeFunction struct {
	Name      string           `json:"Name"`
	Position  deadcodePosition `json:"Position"`
	Generated bool             `json:"Generated"`
	Marker    bool             `json:"Marker"`
}

type deadcodePosition struct {
	File string `json:"File"`
	Line int    `json:"Line"`
	Col  int    `json:"Col"`
}

func main() {
	allowlistPath := flag.String("allowlist", "tools/go/deadcode/allowlist.txt", "allowlist file")
	flag.Parse()

	packages, err := analysisPackages()
	if err != nil {
		fail(err)
	}
	raw, err := runOfficialDeadcode(packages)
	if err != nil {
		fail(err)
	}
	dead, err := parseProductionDeadcode(raw)
	if err != nil {
		fail(err)
	}
	allow, err := readAllowlist(*allowlistPath)
	if err != nil {
		fail(err)
	}
	unexpected, stale := diffDeadcode(dead, allow)
	if len(unexpected) == 0 && len(stale) == 0 {
		fmt.Println("deadcode: all unreachable owner functions are accounted for")
		return
	}
	for _, key := range unexpected {
		fmt.Printf("deadcode: unreachable production function: %s (%s)\n", key, dead[key])
	}
	for _, key := range stale {
		fmt.Printf("deadcode: allowlisted entry is no longer unreachable: %s\n", key)
	}
	fmt.Fprintf(os.Stderr, "deadcode: %d unreachable production function(s), %d stale allowlist entr(ies)\n", len(unexpected), len(stale))
	os.Exit(1)
}

// targetPackage reports whether an import path is a production package the
// dead-code boundary covers. A cmd/ entry-point package is excluded because it
// is a program root, not a subject, and the generated contract client is
// excluded because it is not an owner implementation.
func targetPackage(importPath string) bool {
	if importPath == contractsPrefix || strings.HasPrefix(importPath, contractsPrefix+"/") {
		return false
	}
	if strings.HasPrefix(importPath, servicesPrefix) {
		remainder := strings.TrimPrefix(importPath, servicesPrefix)
		_, rest, found := strings.Cut(remainder, "/")
		if !found {
			return false
		}
		return !strings.HasPrefix(rest, "cmd/")
	}
	if importPath == consoleBFFPrefix {
		return true
	}
	if strings.HasPrefix(importPath, consoleBFFPrefix+"/") {
		rest := strings.TrimPrefix(importPath, consoleBFFPrefix+"/")
		return !strings.HasPrefix(rest, "cmd/")
	}
	return false
}

func runOfficialDeadcode(packages []string) ([]byte, error) {
	args := []string{"tool", "deadcode", "-json", "-test", "-filter=^opl-cloud/"}
	args = append(args, packages...)
	cmd := exec.Command("go", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("go tool deadcode failed: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("go tool deadcode failed: %w", err)
	}
	return stdout.Bytes(), nil
}

// analysisPackages returns the module's tracked packages, which are the
// packages the analyzer loads.
//
// The list is the tracked packages rather than "./..." on purpose. The
// analyzer's roots are the main packages and, with -test, the test binary of
// every package it loads — so the packages that are loaded decide what the
// boundary means, and every tracked package must be loaded for the boundary to
// cover the repository. The repository keeps its ignored scratch directories
// inside the tree, and a scratch program that does not compile would otherwise
// be loaded and fail the whole check with a file that is not part of the
// repository.
func analysisPackages() ([]string, error) {
	root, err := repositoryRoot()
	if err != nil {
		return nil, err
	}
	tracked, err := trackedGoDirectories(root)
	if err != nil {
		return nil, err
	}
	listed, err := listModulePackages()
	if err != nil {
		return nil, err
	}
	packages := selectTrackedPackages(listed, root, tracked)
	if len(packages) == 0 {
		return nil, fmt.Errorf("no tracked package to analyse; the repository's packages are not tracked")
	}
	return packages, nil
}

// selectTrackedPackages keeps the packages the repository actually tracks. A
// package in an untracked directory is a scratch program: it is not part of
// the boundary, and it must not be loaded by the analyzer.
func selectTrackedPackages(packages []listedPackage, root string, tracked map[string]bool) []string {
	selected := []string{}
	for _, pkg := range packages {
		if pkg.ImportPath == "" || pkg.Name == "" || pkg.Dir == "" {
			continue
		}
		rel, err := filepath.Rel(root, pkg.Dir)
		if err != nil {
			continue
		}
		if !tracked[filepath.ToSlash(rel)] {
			continue
		}
		selected = append(selected, pkg.ImportPath)
	}
	sort.Strings(selected)
	return selected
}

// listedPackage is one package of the module as the tool needs it.
type listedPackage struct {
	ImportPath string
	Name       string
	Dir        string
}

// listModulePackages lists the module's packages. A package that does not load
// is reported rather than fatal: the boundary is decided by the tracked
// packages, and an untracked package that does not compile is not one of them.
func listModulePackages() ([]listedPackage, error) {
	cmd := exec.Command("go", "list", "-e", "-f", "{{.ImportPath}}\t{{.Name}}\t{{.Dir}}", "./...")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("go list failed: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("go list failed: %w", err)
	}
	packages := []listedPackage{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(fields) != 3 {
			continue
		}
		importPath := strings.TrimSpace(fields[0])
		if importPath == "" {
			continue
		}
		packages = append(packages, listedPackage{
			ImportPath: importPath,
			Name:       strings.TrimSpace(fields[1]),
			Dir:        strings.TrimSpace(fields[2]),
		})
	}
	return packages, nil
}

// repositoryRoot returns the working tree's root directory.
func repositoryRoot() (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git rev-parse --show-toplevel failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	root := strings.TrimSpace(stdout.String())
	if root == "" {
		return "", fmt.Errorf("git rev-parse --show-toplevel returned no working tree")
	}
	return root, nil
}

// trackedGoDirectories returns the repository directories that hold at least
// one tracked Go file, relative to the repository root.
func trackedGoDirectories(root string) (map[string]bool, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--", "*.go")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git ls-files failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	directories := map[string]bool{}
	for _, file := range strings.Split(stdout.String(), "\x00") {
		if file == "" {
			continue
		}
		directories[filepath.ToSlash(filepath.Dir(file))] = true
	}
	return directories, nil
}

// parseProductionDeadcode keeps the unreachable production declarations of the
// Cloud owner packages. A key is package-qualified: "<import path>.<Symbol>"
// for a package-level symbol and "<import path>.<ReceiverType>.<name>" for a
// method.
func parseProductionDeadcode(raw []byte) (map[string]string, error) {
	dead := map[string]string{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return dead, nil
	}
	var packages []deadcodePackage
	if err := json.Unmarshal(trimmed, &packages); err != nil {
		return nil, fmt.Errorf("decode deadcode json: %w", err)
	}
	for _, pkg := range packages {
		if !targetPackage(pkg.Path) {
			continue
		}
		for _, fn := range pkg.Funcs {
			if fn.Generated || fn.Marker || strings.HasSuffix(fn.Position.File, "_test.go") {
				continue
			}
			dead[pkg.Path+"."+fn.Name] = fmt.Sprintf("%s:%d", fn.Position.File, fn.Position.Line)
		}
	}
	return dead, nil
}

func diffDeadcode(dead map[string]string, allow map[string]bool) (unexpected, stale []string) {
	for key := range dead {
		if !allow[key] {
			unexpected = append(unexpected, key)
		}
	}
	for key := range allow {
		if _, ok := dead[key]; !ok {
			stale = append(stale, key)
		}
	}
	sort.Strings(unexpected)
	sort.Strings(stale)
	return unexpected, stale
}

// readAllowlist loads the explicit allowlist. Every line is one package-
// qualified symbol key followed by a "#" reason stating why the declaration
// cannot simply be deleted. A key without a reason is refused.
func readAllowlist(path string) (map[string]bool, error) {
	allow := map[string]bool{}
	lines, err := readLines(path)
	if err != nil {
		if os.IsNotExist(err) {
			return allow, nil
		}
		return nil, err
	}
	for _, line := range lines {
		key := line
		reason := ""
		if i := strings.Index(key, "#"); i >= 0 {
			reason = strings.TrimSpace(key[i+1:])
			key = strings.TrimSpace(key[:i])
		} else if i := strings.Index(key, "\t"); i >= 0 {
			reason = strings.TrimSpace(key[i+1:])
			key = strings.TrimSpace(key[:i])
		}
		if key == "" {
			continue
		}
		if reason == "" {
			return nil, fmt.Errorf("allowlist entry %q carries no reason why it cannot simply be deleted", key)
		}
		allow[key] = true
	}
	return allow, nil
}

// readLines returns the non-empty, trimmed lines of a file that are not whole
// line comments.
func readLines(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	lines := []string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "deadcode:", err)
	os.Exit(2)
}
