package arrans_overlay_workflow_builder

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	workflowRunAdvisory  = 16000
	workflowRunHard      = 18000
	workflowFileAdvisory = 250000
	workflowFileHard     = 400000
)

type workflowBudgetMeasurement struct {
	location             string
	metric               string
	size, advisory, hard int
}

// countRunCharacters uses decoded Unicode code points, allowing for every LF
// becoming CRLF on transfer. Existing CRLF pairs are not counted twice.
func countRunCharacters(run string) int {
	return utf8.RuneCountInString(run) + strings.Count(run, "\n") - strings.Count(run, "\r\n")
}

// measureWorkflowBudget checks the actual normalized YAML, not its source
// template. YAML decoding resolves quoting, block indentation and folding.
func measureWorkflowBudget(filename, source string, content []byte) ([]workflowBudgetMeasurement, error) {
	location := fmt.Sprintf("%s (config %s)", filename, source)
	measurements := []workflowBudgetMeasurement{{location: location, metric: "workflow bytes", size: len(content), advisory: workflowFileAdvisory, hard: workflowFileHard}}
	// Reject excessively large files before parsing them.
	if len(content) > workflowFileHard {
		return measurements, nil
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string  `yaml:"name"`
				Run  *string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	if err := decoder.Decode(&workflow); err != nil {
		return nil, fmt.Errorf("%s: decoding workflow for size budgets: %w", location, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%s: workflow must contain a single YAML document", location)
	}
	jobs := make([]string, 0, len(workflow.Jobs))
	for job := range workflow.Jobs {
		jobs = append(jobs, job)
	}
	sort.Strings(jobs)
	for _, job := range jobs {
		for i, step := range workflow.Jobs[job].Steps {
			if step.Run == nil {
				continue
			}
			measurements = append(measurements, workflowBudgetMeasurement{
				location: fmt.Sprintf("%s, job %s, step %d %q", location, job, i+1, step.Name),
				metric:   "run characters (CRLF allowance)", size: countRunCharacters(*step.Run), advisory: workflowRunAdvisory, hard: workflowRunHard,
			})
		}
	}
	return measurements, nil
}

func validateWorkflowBudget(measurements []workflowBudgetMeasurement) error {
	var failures []error
	for _, m := range measurements {
		switch {
		case m.size > m.hard:
			failures = append(failures, fmt.Errorf("%s: %s %d exceeds hard budget %d; reduce or split the generated workflow/run step (no outputs written)", m.location, m.metric, m.size, m.hard))
		case m.size > m.advisory:
			log.Printf("Warning: %s: %s %d exceeds advisory budget %d (hard %d)", m.location, m.metric, m.size, m.advisory, m.hard)
		}
	}
	return errors.Join(failures...)
}

// reportWorkflowBudgets logs the largest five of each metric for a generated
// batch, including in the existing pinned downstream CI generation step.
func reportWorkflowBudgets(measurements []workflowBudgetMeasurement) {
	var files, totalBytes, steps int
	for _, m := range measurements {
		if m.metric == "workflow bytes" {
			files++
			totalBytes += m.size
		} else {
			steps++
		}
	}
	log.Printf("Workflow sizes: %d workflows, %d total bytes, %d run steps", files, totalBytes, steps)
	for _, metric := range []string{"run characters (CRLF allowance)", "workflow bytes"} {
		var sorted []workflowBudgetMeasurement
		for _, m := range measurements {
			if m.metric == metric {
				sorted = append(sorted, m)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].size > sorted[j].size })
		for _, m := range sorted[:min(5, len(sorted))] {
			log.Printf("Workflow size: %s: %d %s (hard %d)", m.location, m.size, m.metric, m.hard)
		}
	}
}
