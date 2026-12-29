package arrans_overlay_workflow_builder

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorkflowBudgetRunBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, run string
		want      int
		reject    bool
	}{
		{"advisory boundary", strings.Repeat("a", workflowRunAdvisory), workflowRunAdvisory, false},
		{"hard boundary", strings.Repeat("a", workflowRunHard), workflowRunHard, false},
		{"hard exceeded", strings.Repeat("a", workflowRunHard+1), workflowRunHard + 1, true},
		{"unicode", strings.Repeat("é界", workflowRunHard/2), workflowRunHard, false},
		{"unicode exceeded", strings.Repeat("界", workflowRunHard+1), workflowRunHard + 1, true},
		{"LF allowance", strings.Repeat("a", workflowRunHard-1) + "\n", workflowRunHard + 1, true},
		{"CRLF literal", "a\r\nb", 4, false},
		{"expression source counted", "${{ env.foo }}", 14, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yaml := fmt.Sprintf("jobs:\n  compile:\n    steps:\n      - name: Fixture\n        run: %q\n", tc.run)
			m, err := measureWorkflowBudget("fixture.yaml", "test.config:app-misc/pkg", []byte(yaml))
			require.NoError(t, err)
			require.Len(t, m, 2)
			require.Equal(t, tc.want, m[1].size)
			err = validateWorkflowBudget(m)
			if tc.reject {
				require.ErrorContains(t, err, "fixture.yaml (config test.config:app-misc/pkg), job compile, step 1 \"Fixture\"")
				require.ErrorContains(t, err, "exceeds hard budget 18000")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestWorkflowBudgetDecodedBlockStyles(t *testing.T) {
	for _, tc := range []struct {
		style string
		want  int
	}{{"|", 6}, {"|-", 4}, {">-", 3}} {
		t.Run(tc.style, func(t *testing.T) {
			for _, newline := range []string{"\n", "\r\n"} {
				data := strings.ReplaceAll("jobs:\n  a:\n    steps:\n      - run: "+tc.style+"\n          x\n          y\n", "\n", newline)
				m, err := measureWorkflowBudget("fixture.yaml", "test.config", []byte(data))
				require.NoError(t, err)
				require.Equal(t, tc.want, m[1].size)
			}
		})
	}
}

func TestWorkflowBudgetFileBoundaries(t *testing.T) {
	for _, n := range []int{workflowFileAdvisory, workflowFileAdvisory + 1, workflowFileHard, workflowFileHard + 1} {
		data := []byte("jobs: {}\n#" + strings.Repeat("x", n-len("jobs: {}\n#")))
		m, err := measureWorkflowBudget("large.yaml", "test.config", data)
		require.NoError(t, err)
		require.Equal(t, n, m[0].size)
		err = validateWorkflowBudget(m)
		if n > workflowFileHard {
			require.ErrorContains(t, err, "workflow bytes 400001 exceeds hard budget 400000")
		} else {
			require.NoError(t, err)
		}
	}
}

func TestWorkflowBudgetBatchPreservesOutputs(t *testing.T) {
	for _, existing := range []bool{true, false} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			first := makeValidConfig("app-misc", "first-bin")
			second := makeValidConfig("app-misc", "oversized-bin")
			second.CustomJobSteps = "- name: Giant fixture\n  run: |-\n    " + strings.Repeat("x", workflowRunHard+1)
			if existing {
				require.NoError(t, os.MkdirAll(dir, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "app-misc-first-bin-update.yaml"), []byte("original"), 0600))
			}
			err := GenerateGithubWorkflowsFromInputConfigs("budget.config", []*InputConfig{first, second}, dir, "test", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			require.ErrorContains(t, err, "Giant fixture")
			require.ErrorContains(t, err, "18001 exceeds hard budget 18000")
			if existing {
				data, err := os.ReadFile(filepath.Join(dir, "app-misc-first-bin-update.yaml"))
				require.NoError(t, err)
				require.Equal(t, "original", string(data))
				info, err := os.Stat(filepath.Join(dir, "app-misc-first-bin-update.yaml"))
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0600), info.Mode().Perm())
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Len(t, entries, 1)
			} else {
				_, err := os.Stat(dir)
				require.ErrorIs(t, err, os.ErrNotExist)
			}
		})
	}
}

func TestWorkflowBudgetSingleGeneratorRejects(t *testing.T) {
	cfg := makeValidConfig("app-misc", "large-bin")
	cfg.CustomJobSteps = "- name: Oversized step\n  run: |-\n    " + strings.Repeat("z", workflowRunHard+1)
	dir := t.TempDir()
	target := filepath.Join(dir, "app-misc-large-bin-update.yaml")
	require.NoError(t, os.WriteFile(target, []byte("original"), 0600))
	tmpl, err := ParseWorkflowTemplates()
	require.NoError(t, err)
	err = cfg.GenerateGithubWorkflow("test.config", time.Now(), tmpl, dir, "test")
	require.ErrorContains(t, err, "Oversized step")
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "original", string(data))
}

// The existing high-variant fixture uses the real native path and exercises
// synthetic combinations with legacy fallback switches. A valid preview is not
// permission to publish an oversized workflow.
func TestWorkflowBudgetHighVariantPublication(t *testing.T) {
	data, err := os.ReadFile("examples/example.config")
	require.NoError(t, err)
	configs, err := ParseInputConfigReader(strings.NewReader(string(data)))
	require.NoError(t, err)
	var large *InputConfig
	for _, cfg := range configs {
		if cfg.Type == "Github Binary Release" && cfg.EbuildName == "chezmoi-bin.ebuild" {
			large = cfg
			break
		}
	}
	require.NotNil(t, large)
	for _, tc := range []struct {
		name, customURL string
		checkSize       bool
	}{
		{name: "native"}, {name: "asset-size fallback", checkSize: true}, {name: "custom download fallback", customURL: "https://example.org/releases/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := *large
			cfg.CustomDownloadUrl = tc.customURL
			if tc.checkSize {
				cfg.Workarounds = make(map[string]string, len(large.Workarounds)+1)
				for k, v := range large.Workarounds {
					cfg.Workarounds[k] = v
				}
				cfg.Workarounds["Check Asset Size"] = ""
			}
			fixed := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
			dir := t.TempDir()
			tmpl, err := ParseWorkflowTemplates()
			require.NoError(t, err)
			target, output, err := cfg.RenderGithubWorkflow("examples/example.config", fixed, tmpl, dir, "test")
			require.NoError(t, err)
			m, err := measureWorkflowBudget(target, "examples/example.config", output)
			require.NoError(t, err)
			var largest int
			for _, v := range m {
				if v.metric == "run characters (CRLF allowance)" {
					largest = max(largest, v.size)
				}
			}
			t.Logf("largest decoded run: %d characters (CRLF allowance)", largest)
			err = cfg.GenerateGithubWorkflow("examples/example.config", fixed, tmpl, dir, "test")
			if tc.name == "native" {
				require.LessOrEqual(t, largest, workflowRunHard)
			}
			if largest > workflowRunHard {
				require.ErrorContains(t, err, "Process each release")
				require.ErrorContains(t, err, fmt.Sprintf("%d exceeds hard budget 18000", largest))
				_, err = os.Stat(target)
				require.ErrorIs(t, err, os.ErrNotExist)
			} else {
				require.NoError(t, err)
				actual, err := os.ReadFile(target)
				require.NoError(t, err)
				require.Equal(t, output, actual)
			}
		})
	}
}
