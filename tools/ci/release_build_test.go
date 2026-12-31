package ci

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

// sbomStub stands in for Trivy: its SBOM names the programs that it was given, and the module of
// each unless $NO_MODULES is set.
const sbomStub = `#!/usr/bin/env bash
while [[ $1 != --output ]]; do shift; done
out=$2
modules='{"type":"library","purl":"pkg:golang/example.com/dep@v1.0.0"}'
[[ -z ${NO_MODULES:-} ]] || modules='{"type":"library","purl":"pkg:golang/stdlib@v1"}'
{
  echo '{"bomFormat":"CycloneDX","metadata":{"component":{"name":"."}},"components":['"$modules"
  for each in */*; do
    [[ -n ${ONE_PROGRAM:-} && $each != *linux_amd64* ]] ||
      printf ',{"type":"application","name":"%s"}' "$each"
  done
  echo ']}'
} >"$out"
`

// releaseRepository is a module with a small permit-mcp, with a dependency, and the commit and the
// tag of a release.
func releaseRepository(t *testing.T, tags ...string) repository {
	t.Helper()
	r := newModuleRepository(t, map[string]string{
		"LICENSE": "a license\n", "README.md": "a readme\n",
		".gitignore": "/bin/\n",
		"dep/go.mod": "module example.com/dep\n",
		"dep/dep.go": `package dep

import "os"

const Name = "permit-mcp "

func init() {
	if path := os.Getenv("RAN"); path != "" {
		os.WriteFile(path, nil, 0o600)
	}
}
`,
		"cmd/permit-mcp/main.go": `package main

import (
	"os"
	"runtime/debug"

	"example.com/dep"
)

func main() {
	info, _ := debug.ReadBuildInfo()
	os.Stdout.WriteString(dep.Name + info.Main.Version + "\n")
}
`,
	})
	// The module of a tag v2 ends in /v2, or the go command does not stamp the tag.
	mod := strings.Replace(read(t, filepath.Join(r.dir, "go.mod")), "example.com/m\n",
		"example.com/m/v2\n", 1)
	r.write("go.mod", mod+"\nrequire example.com/dep v1.0.0\n\n"+
		"replace example.com/dep => ./dep\n", 0o600)
	const archiver = "tools/cmd/archive/main.go"
	r.write(archiver, read(t, filepath.Join(repoRoot(t), archiver)), 0o600)
	r.write("bin/trivy", sbomStub, 0o700)
	r.commit()
	for _, tag := range tags {
		r.git("tag", tag)
	}
	return r
}

// archiveFiles returns the names of the files in an archive, with their content.
func archiveFiles(t *testing.T, path string) map[string]string {
	t.Helper()
	files := map[string]string{}
	add := func(name string, r io.Reader) {
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(content)
	}
	if strings.HasSuffix(path, ".zip") {
		r, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		for _, f := range r.File {
			content, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			add(f.Name, content)
		}
		return files
	}
	r, err := gzip.NewReader(strings.NewReader(read(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	for archive := tar.NewReader(r); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		add(header.Name, archive)
	}
}

func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// releaseFiles are the names of the files of a release of a version, without the signature.
func releaseFiles(version string) []string {
	var names []string
	for _, platform := range []string{
		"darwin_amd64.tar.gz", "darwin_arm64.tar.gz", "linux_amd64.tar.gz", "linux_arm64.tar.gz",
		"windows_amd64.zip", "windows_arm64.zip",
	} {
		names = append(names, "permit-mcp_"+version+"_"+platform)
	}
	return append(names, "sbom.cdx.json")
}

func TestReleaseBuild(t *testing.T) {
	r := releaseRepository(t, "v2.0.0-rc.1")
	ran := filepath.Join(t.TempDir(), "ran")
	output := filepath.Join(t.TempDir(), "output")
	// A go command that records the toolchain that it is told to use.
	command, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	s := newStubs(t)
	s.write("go", `#!/bin/sh
echo "$GOTOOLCHAIN $*" >>"$STUB/calls"
exec `+command+` "$@"
`)
	env := s.env(append(goEnv(t), "GOTOOLCHAIN=auto", "RAN="+ran, "GITHUB_OUTPUT="+output)...)
	r.script(env, "release-build.sh", "v2.0.0-rc.1", "dist").want(t, 0, "Built the files of v2.0.0")
	// The code of a dependency could change the files before they are hashed and signed.
	if _, err = os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the build ran the code of a dependency: %v", err)
	}
	// With another Go, the archives of the same commit can be others.
	toolchain := regexp.MustCompile(`(?m)^toolchain (\S+)$`).
		FindStringSubmatch(read(t, filepath.Join(r.dir, "go.mod")))
	var builds, pinned int
	for line := range strings.Lines(s.calls()) {
		if strings.Contains(line, " build ") {
			builds++
			if len(toolchain) == 2 && strings.HasPrefix(line, toolchain[1]+" ") {
				pinned++
			}
		}
	}
	if builds != 7 || pinned != builds {
		t.Errorf("%d of %d builds use the toolchain of go.mod, want 7 of 7:\n%s", pinned, builds,
			s.calls())
	}
	names := releaseFiles("2.0.0-rc.1")
	var sums strings.Builder
	for _, name := range names {
		sum := sha256.Sum256([]byte(read(t, filepath.Join(r.dir, "dist", name))))
		sums.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	if got := read(t, filepath.Join(r.dir, "dist", "checksums.txt")); got != sums.String() {
		t.Errorf("checksums.txt holds\n%s, want\n%s", got, sums.String())
	}
	// The job that publishes takes only files with this hash.
	if got, want := read(t, output), "checksums="+hashOf(sums.String())+"\n"; got != want {
		t.Errorf("the output of the job is %q, want %q", got, want)
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, "dist"))
	if err != nil || len(entries) != len(names)+1 {
		t.Errorf("dist holds %v, %v", entries, err)
	}
	for _, name := range names[:6] {
		files := archiveFiles(t, filepath.Join(r.dir, "dist", name))
		program := "permit-mcp"
		if strings.Contains(name, "windows") {
			program += ".exe"
		}
		if len(files) != 3 || files["LICENSE"] != "a license\n" ||
			files["README.md"] != "a readme\n" || files[program] == "" {
			t.Errorf("%s does not hold %s, LICENSE and README.md alone", name, program)
		}
	}
	// The settings with which image.sh builds: a program that needs no library of the computer, and
	// that does not name the folder where it was built.
	program := filepath.Join(t.TempDir(), "permit-mcp")
	files := archiveFiles(t, filepath.Join(r.dir, "dist", names[2]))
	if err = os.WriteFile(program, []byte(files["permit-mcp"]), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []debug.BuildSetting{
		{Key: "-trimpath", Value: "true"}, {Key: "CGO_ENABLED", Value: "0"},
	} {
		if !slices.Contains(info.Settings, want) {
			t.Errorf("not built with %s=%s, but %v", want.Key, want.Value, info.Settings)
		}
	}
	// The path of the machine is no part of the release.
	if sbom := read(t, filepath.Join(r.dir, "dist", "sbom.cdx.json")); !strings.Contains(sbom,
		`"name": "permit-mcp"`) || !strings.Contains(sbom, `"version": "v2.0.0-rc.1"`) {
		t.Errorf("the SBOM does not name the release:\n%s", sbom)
	}

	// dist would make the checkout a changed one, and a release never replaces its files.
	r.script(env, "release-build.sh", "v2.0.0-rc.1", "dist").want(t, 2, "exists")
	first := filepath.Join(t.TempDir(), "first")
	if err := os.Rename(filepath.Join(r.dir, "dist"), first); err != nil {
		t.Fatal(err)
	}
	r.script(env, "release-build.sh", "v2.0.0-rc.1", "dist").want(t, 0, "")
	for _, name := range names[:6] {
		if read(t, filepath.Join(first, name)) != read(t, filepath.Join(r.dir, "dist", name)) {
			t.Errorf("%s differs for the same commit", name)
		}
	}
}

func TestReleaseBuildRefuses(t *testing.T) {
	tests := []struct {
		name, tag string
		tags      []string
		change    func(repository)
		env       []string
		code      int
		want      string
	}{
		{name: "a tag of 1.x", tag: "v1.0.0", tags: []string{"v1.0.0"}, code: 1, want: "2.x"},
		{
			name: "no such tag", tag: "v2.0.1", tags: []string{"v2.0.0"},
			code: 1, want: "carries the version v2.0.0",
		},
		{
			// The go command stamps the highest version of a commit.
			name: "a pre-release of a commit that has its release", tag: "v2.0.0-rc.1",
			tags: []string{"v2.0.0-rc.1", "v2.0.0"}, code: 1, want: "carries the version v2.0.0",
		},
		{
			name: "a changed checkout", tag: "v2.0.0", tags: []string{"v2.0.0"},
			change: func(r repository) { r.write("README.md", "changed\n", 0o600) },
			code:   1, want: "carries the version v2.0.0+dirty",
		},
		{
			name: "an SBOM without the modules", tag: "v2.0.0", tags: []string{"v2.0.0"},
			env: []string{"NO_MODULES=1"}, code: 2, want: "the SBOM lacks",
		},
		{
			name: "an SBOM of one program", tag: "v2.0.0", tags: []string{"v2.0.0"},
			env: []string{"ONE_PROGRAM=1"}, code: 2, want: "the SBOM lacks",
		},
	}
	for _, tt := range tests {
		// Made here, as Linux does not start a program while a process that another case starts
		// holds it open for writing.
		r := releaseRepository(t, tt.tags...)
		if tt.change != nil {
			tt.change(r)
		}
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r.script(slices.Concat(goEnv(t), tt.env), "release-build.sh", tt.tag, "dist").
				want(t, tt.code, tt.want)
			if _, err := os.Stat(filepath.Join(r.dir, "dist")); !os.IsNotExist(err) {
				t.Errorf("a build that failed left dist: %v", err)
			}
		})
	}
}
