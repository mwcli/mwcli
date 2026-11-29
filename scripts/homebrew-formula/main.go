// Command homebrew-formula prints the Homebrew formula Formula/mw.rb for
// mwcli/homebrew-tap from a release's GoReleaser checksums.txt. The formula
// installs the prebuilt macOS and Linux archives of that release.
//
//	go run ./scripts/homebrew-formula 0.5.0 dist/checksums.txt > Formula/mw.rb
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"text/template"

	"golang.org/x/mod/semver"
)

var platforms = []struct{ goos, goarch string }{
	{"darwin", "arm64"},
	{"darwin", "amd64"},
	{"linux", "arm64"},
	{"linux", "amd64"},
}

var formula = template.Must(template.New("mw.rb").Parse(`# Written by the mwcli release workflow for each final release; do not edit by hand.
class Mw < Formula
  desc "MediaWiki CLI for editors: log in, read and edit pages on any wiki"
  homepage "https://github.com/mwcli/mwcli"
  version "{{.Version}}"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "{{.URL "darwin" "arm64"}}"
      sha256 "{{.SHA "darwin" "arm64"}}"
    end
    on_intel do
      url "{{.URL "darwin" "amd64"}}"
      sha256 "{{.SHA "darwin" "amd64"}}"
    end
  end

  on_linux do
    on_arm do
      url "{{.URL "linux" "arm64"}}"
      sha256 "{{.SHA "linux" "arm64"}}"
    end
    on_intel do
      url "{{.URL "linux" "amd64"}}"
      sha256 "{{.SHA "linux" "amd64"}}"
    end
  end

  def install
    bin.install "mw"
  end

  test do
    assert_match "mw version #{version}", shell_output("#{bin}/mw --version")
  end
end
`))

type release struct {
	Version string
	sums    map[string]string
}

func (r release) archive(goos, goarch string) string {
	return fmt.Sprintf("mw_%s_%s_%s.tar.gz", r.Version, goos, goarch)
}

func (r release) URL(goos, goarch string) string {
	return fmt.Sprintf("https://github.com/mwcli/mwcli/releases/download/v%s/%s", r.Version, r.archive(goos, goarch))
}

func (r release) SHA(goos, goarch string) string {
	return r.sums[r.archive(goos, goarch)]
}

func main() {
	if len(os.Args) != 3 {
		fail(fmt.Errorf("usage: homebrew-formula VERSION CHECKSUMS"))
	}
	f, err := os.Open(os.Args[2])
	if err != nil {
		fail(err)
	}
	defer f.Close()
	if err := write(os.Stdout, os.Args[1], f); err != nil {
		fail(err)
	}
}

// write prints the formula for version, taking the archive SHA-256 sums from
// checksums, in the "<sha256>  <file>" lines of GoReleaser's checksums.txt.
func write(w io.Writer, version string, checksums io.Reader) error {
	if tag := "v" + version; semver.Canonical(tag) != tag || semver.Prerelease(tag) != "" {
		return fmt.Errorf("version %q is not a final version X.Y.Z", version)
	}
	r := release{Version: version, sums: map[string]string{}}
	s := bufio.NewScanner(checksums)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 2 {
			r.sums[fields[1]] = fields[0]
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	for _, p := range platforms {
		sum := r.SHA(p.goos, p.goarch)
		if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
			return fmt.Errorf("no SHA-256 for %s in checksums", r.archive(p.goos, p.goarch))
		}
	}
	return formula.Execute(w, r)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "homebrew-formula:", err)
	os.Exit(1)
}
