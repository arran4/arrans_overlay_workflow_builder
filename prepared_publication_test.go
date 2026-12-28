package arrans_overlay_workflow_builder

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/txtar"
	"gopkg.in/yaml.v3"
)

type publicationStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

// Render the real workflow, not a test-only imitation of the shared step.
func publicationSteps(t *testing.T, features string) (publicationStep, publicationStep) {
	t.Helper()
	cfg := `Type Github Binary Release
GithubProjectUrl https://github.com/test/test
Category app-admin
EbuildName test-bin
Description Test
Homepage https://example.test/
License MIT
Binary amd64=>test-${VERSION}.tar.gz > test > test
` + features
	configs, e := ParseInputConfigReader(strings.NewReader(cfg))
	require.NoError(t, e)
	require.Len(t, configs, 1)
	tmpls, e := ParseWorkflowTemplates()
	require.NoError(t, e)
	data := &GenerateGithubBinaryTemplateData{GenerateGithubWorkflowBase: &GenerateGithubWorkflowBase{Version: "fixture", ConfigFile: "fixture.config", Now: time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC), Schedule: "24 2 * * *", InputConfig: configs[0]}}
	var out bytes.Buffer
	require.NoError(t, tmpls.ExecuteTemplate(&out, "github-binary.tmpl", data))
	var workflow struct {
		Jobs map[string]struct {
			Steps []publicationStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(out.Bytes(), &workflow))
	var setup, publish publicationStep
	for _, step := range workflow.Jobs["check-and-create-ebuild"].Steps {
		switch step.Name {
		case "Set up Git":
			setup = step
		case "Commit and push changes":
			publish = step
		}
	}
	require.Equal(t, "publication_base", setup.ID)
	require.NotEmpty(t, publish.Run)
	return setup, publish
}

func TestPublicationBackendAndRetryConfiguration(t *testing.T) {
	_, native := publicationSteps(t, "")
	require.Equal(t, map[string]string{
		"G2_PUBLICATION_BASE":    "${{ steps.publication_base.outputs.base }}",
		"G2_PUBLICATION_BRANCH":  "${{ steps.publication_base.outputs.branch }}",
		"G2_PUBLICATION_RELEASE": "${{ steps.process_releases.outputs.generated_tag }}",
	}, native.Env)
	require.Equal(t, `set -euo pipefail
g2 package publish --repo . --atom "${{ env.ecn }}/${{ env.epn }}" \
  --expected-base "$G2_PUBLICATION_BASE" --branch "$G2_PUBLICATION_BRANCH" \
  --remote origin --mode push --git-backend git \
  --message "Add ebuilds for ${{ env.epn }} release $G2_PUBLICATION_RELEASE"
`, native.Run)
	_, library := publicationSteps(t, "Feature Publication Git Backend => go-git\nFeature Publication Retry Nonoverlap\n")
	require.Equal(t, "${{ github.token }}", library.Env["G2_PUBLICATION_TOKEN"])
	require.Equal(t, `set -euo pipefail
g2 package publish --repo . --atom "${{ env.ecn }}/${{ env.epn }}" \
  --expected-base "$G2_PUBLICATION_BASE" --branch "$G2_PUBLICATION_BRANCH" \
  --remote origin --mode push --git-backend go-git \
  --to-token-env G2_PUBLICATION_TOKEN --to-token-user x-access-token \
  --retry-nonoverlap \
  --message "Add ebuilds for ${{ env.epn }} release $G2_PUBLICATION_RELEASE"
`, library.Run)
	for _, tc := range []struct{ features, want string }{
		{"Feature Publication Git Backend => auto\n", "Feature Publication Git Backend must be git or go-git"},
		{"Feature Publication Retry Nonoverlap => yes\n", "Feature Publication Retry Nonoverlap must be true or false"},
	} {
		cfg := `Type Github Binary Release
GithubProjectUrl https://github.com/test/test
Category app-admin
EbuildName test-bin
Description Test
Homepage https://example.test/
License MIT
` + tc.features
		_, e := ParseInputConfigReader(strings.NewReader(cfg))
		require.Error(t, e)
		require.ErrorContains(t, e, tc.want)
	}
}

// The same nine disposable bare-remotes as #212; native Git fixtures never
// run in an ordinary unit suite. CI opts in with a real published G2 binary.
func TestReleasedG2PreparedPublication(t *testing.T) {
	if os.Getenv("WFBUILDER_TEST_PUBLICATION") != "1" {
		t.Skip("opt-in released G2 publication integration")
	}
	g2 := verifyG2Available(t)
	const recipe = "app-admin/test-bin/test-bin-1.0.ebuild"
	const replacement = "app-admin/test-bin/test-bin-2.0.ebuild"
	const cache = "metadata/md5-cache/app-admin/test-bin-1.0"
	const replacementCache = "metadata/md5-cache/app-admin/test-bin-2.0"
	const sibling = "metadata/md5-cache/app-admin/test-bin-1bar-1.0"
	const absentCache = "metadata/cache/app-admin/test-bin-1.0"
	fixture, e := txtar.ParseFile("testdata/publication/published.txtar")
	require.NoError(t, e)
	for _, scenario := range []string{"owned deletion", "up-to-date", "pre-staged outside", "unstaged outside", "retained cache deletion", "remote independent", "remote independent strict", "remote owned", "remote cache addition", "rejected push", "checkout changed"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			bare := filepath.Join(root, "remote.git")
			work := filepath.Join(root, "work")
			competitor := filepath.Join(root, "competitor")
			home := filepath.Join(root, "home")
			require.NoError(t, os.Mkdir(home, 0700))
			output := filepath.Join(root, "github_output")
			env := []string{"PATH=" + filepath.Dir(g2) + ":" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GITHUB_OUTPUT=" + output}
			command := func(dir, name string, args ...string) ([]byte, error) {
				t.Helper()
				c := exec.Command(name, args...)
				c.Dir = dir
				c.Env = env
				return c.CombinedOutput()
			}
			run := func(dir string, args ...string) []byte {
				t.Helper()
				out, e := command(dir, "git", args...)
				require.NoError(t, e, "%v: %s", args, out)
				return out
			}
			put := func(dir, p, contents string) {
				t.Helper()
				name := filepath.Join(dir, p)
				require.NoError(t, os.MkdirAll(filepath.Dir(name), 0755))
				require.NoError(t, os.WriteFile(name, []byte(contents), 0644))
			}
			remove := func(p string) { t.Helper(); require.NoError(t, os.Remove(filepath.Join(work, p))) }
			run(root, "init", "--bare", "--initial-branch=main", bare)
			run(root, "clone", bare, work)
			run(work, "config", "user.name", "Fixture")
			run(work, "config", "user.email", "fixture@example.invalid")
			put(work, recipe, "old recipe\n")
			put(work, cache, "old cache\n")
			put(work, sibling, "sibling cache\n")
			put(work, "outside", "original\n")
			run(work, "add", ".")
			run(work, "commit", "-m", "initial")
			run(work, "push", "origin", "HEAD:refs/heads/main")
			base := strings.TrimSpace(string(run(work, "rev-parse", "HEAD")))
			run(root, "clone", bare, competitor)
			run(competitor, "config", "user.name", "Fixture")
			run(competitor, "config", "user.email", "fixture@example.invalid")
			features := ""
			if scenario == "remote independent" || scenario == "remote owned" || scenario == "remote cache addition" {
				features = "Feature Publication Retry Nonoverlap\n"
			}
			setup, publish := publicationSteps(t, features)
			out, e := command(work, "bash", "-c", setup.Run)
			require.NoError(t, e, "%s", out)
			actualSetup, e := os.ReadFile(output)
			require.NoError(t, e)
			require.Equal(t, fmt.Sprintf("base=%s\nbranch=main\n", base), string(actualSetup), "capture lease before generation")
			env = append(env, "G2_PUBLICATION_BASE="+base, "G2_PUBLICATION_BRANCH=main", "G2_PUBLICATION_RELEASE=v2.0.0")
			if scenario == "retained cache deletion" {
				remove(cache)
			} else if scenario != "up-to-date" {
				remove(recipe)
				remove(cache)
				put(work, replacement, "new recipe\n")
				put(work, replacementCache, "new cache\n")
			}
			switch scenario {
			case "pre-staged outside":
				put(work, "outside", "outside mutation\n")
				run(work, "add", "outside")
			case "unstaged outside":
				put(work, "outside", "outside mutation\n")
			case "remote independent", "remote independent strict", "remote owned", "remote cache addition":
				p := "outside"
				if scenario == "remote owned" {
					p = recipe
				} else if scenario == "remote cache addition" {
					p = absentCache
				}
				put(competitor, p, "remote mutation\n")
				run(competitor, "add", p)
				run(competitor, "commit", "-m", "competitor")
				run(competitor, "push", "origin", "HEAD:refs/heads/main")
			case "rejected push":
				require.NoError(t, os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0755))
			case "checkout changed":
				run(work, "commit", "--allow-empty", "-m", "changed HEAD after lease")
			}
			before := run(bare, "rev-parse", "main")
			headBefore := run(work, "rev-parse", "HEAD")
			statusBefore := run(work, "status", "--porcelain=v1", "--untracked-files=all", "--no-renames")
			out, e = command(work, "bash", "-c", resolveGithubEnv(publish.Run))
			switch scenario {
			case "owned deletion", "remote independent":
				require.NoError(t, e, "%s", out)
				actual := &txtar.Archive{Files: []txtar.File{{Name: "tree", Data: run(bare, "ls-tree", "-r", "--name-only", "main")}}}
				for _, p := range []string{replacement, sibling, replacementCache, "outside"} {
					actual.Files = append(actual.Files, txtar.File{Name: p, Data: run(bare, "show", "main:"+p)})
				}
				want := fixture
				if scenario == "remote independent" {
					copyFiles := append([]txtar.File(nil), fixture.Files...)
					copyFiles[len(copyFiles)-1].Data = []byte("remote mutation\n")
					want = &txtar.Archive{Files: copyFiles}
					require.Equal(t, headBefore, run(work, "rev-parse", "HEAD"))
					require.Equal(t, statusBefore, run(work, "status", "--porcelain=v1", "--untracked-files=all", "--no-renames"))
				}
				require.Equal(t, string(txtar.Format(want)), string(txtar.Format(actual)))
				require.Equal(t, before, run(bare, "rev-parse", "main^"), "exact direct parent")
			case "up-to-date":
				require.NoError(t, e, "%s", out)
				require.Equal(t, before, run(bare, "rev-parse", "main"))
			default:
				require.Error(t, e, "unsafe success: %s", out)
				require.Equal(t, before, run(bare, "rev-parse", "main"))
				if scenario == "rejected push" {
					require.Equal(t, []byte("new recipe\n"), run(work, "show", "HEAD:"+replacement))
				} else {
					require.Equal(t, headBefore, run(work, "rev-parse", "HEAD"))
					require.Equal(t, statusBefore, run(work, "status", "--porcelain=v1", "--untracked-files=all", "--no-renames"))
				}
			}
		})
	}
}

// Exercise the alternative generated transport against a loopback HTTPS
// smart-Git service. Trust only the synthetic server certificate and use an
// invented token; never contact GitHub or use owner credentials.
func TestReleasedG2PreparedPublicationGoGitHTTPS(t *testing.T) {
	if os.Getenv("WFBUILDER_TEST_PUBLICATION") != "1" {
		t.Skip("opt-in released G2 publication integration")
	}
	g2 := verifyG2Available(t)
	gitPath, e := exec.LookPath("git")
	require.NoError(t, e)
	root := t.TempDir()
	work := filepath.Join(root, "work")
	bare := filepath.Join(root, "remote.git")
	home := filepath.Join(root, "home")
	require.NoError(t, os.Mkdir(home, 0700))
	output := filepath.Join(root, "github_output")
	env := []string{"PATH=" + filepath.Dir(g2) + ":" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GITHUB_OUTPUT=" + output}
	command := func(dir, name string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, e := cmd.CombinedOutput()
		require.NoError(t, e, "%v: %s", args, out)
		return out
	}
	command(root, "git", "init", "--bare", "--initial-branch=main", bare)
	command(root, "git", "clone", bare, work)
	command(work, "git", "config", "user.name", "Fixture")
	command(work, "git", "config", "user.email", "fixture@example.invalid")
	recipe := "app-admin/test-bin/test-bin-1.0.ebuild"
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(work, recipe)), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(work, recipe), []byte("old\n"), 0644))
	command(work, "git", "add", ".")
	command(work, "git", "commit", "-m", "initial")
	command(work, "git", "push", "origin", "HEAD:refs/heads/main")
	base := strings.TrimSpace(string(command(work, "git", "rev-parse", "HEAD")))
	command(bare, "git", "config", "http.receivepack", "true")
	const token = "fixture-token-not-real"
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Dir: root, Env: append(append([]string(nil), env...), "GIT_PROJECT_ROOT="+root, "GIT_HTTP_EXPORT_ALL=1")}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "x-access-token" || p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	cert := filepath.Join(root, "ca.pem")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600))
	remote := server.URL + "/remote.git"
	command(work, "git", "remote", "set-url", "origin", remote)
	setup, publish := publicationSteps(t, "Feature Publication Git Backend => go-git\n")
	command(work, "bash", "-c", setup.Run)
	actualSetup, e := os.ReadFile(output)
	require.NoError(t, e)
	require.Equal(t, fmt.Sprintf("base=%s\nbranch=main\n", base), string(actualSetup))
	require.NoError(t, os.WriteFile(filepath.Join(work, recipe), []byte("new\n"), 0644))
	env = append(env, "SSL_CERT_FILE="+cert, "G2_PUBLICATION_TOKEN="+token, "G2_PUBLICATION_BASE="+base, "G2_PUBLICATION_BRANCH=main", "G2_PUBLICATION_RELEASE=v2.0.0")
	command(work, "bash", "-c", resolveGithubEnv(publish.Run))
	require.Equal(t, []byte("new\n"), command(bare, "git", "show", "main:"+recipe))
	require.Equal(t, base+"\n", string(command(bare, "git", "rev-parse", "main^")))
	require.Equal(t, remote+"\n", string(command(work, "git", "remote", "get-url", "origin")), "configured remote must not be rewritten")
}
