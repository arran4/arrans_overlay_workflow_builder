package arrans_overlay_workflow_builder

import "testing"

func TestUpstreamOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		global    bool
		features  map[string]string
		want      bool
		wantError bool
	}{
		{name: "default"},
		{name: "overlay default", global: true, want: true},
		{name: "opt-in", features: map[string]string{"Upstream Only": ""}, want: true},
		{name: "explicit true", features: map[string]string{"Upstream Only": "true"}, want: true},
		{name: "opt-out", global: true, features: map[string]string{"Upstream Only": "false"}},
		{name: "invalid", features: map[string]string{"Upstream Only": "yes"}, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &GenerateGithubWorkflowBase{InputConfig: &InputConfig{Features: tc.features}, GlobalUpstreamOnly: tc.global}
			got, err := b.UpstreamOnly()
			if (err != nil) != tc.wantError || got != tc.want {
				t.Fatalf("got (%v, %v), want (%v, error=%v)", got, err, tc.want, tc.wantError)
			}
		})
	}
}
