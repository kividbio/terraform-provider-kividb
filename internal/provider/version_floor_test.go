package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestKividbVersionRank(t *testing.T) {
	order := []string{"1.1.3", "1.2.0", "1.2.1-rc2", "1.2.1-rc3", "1.2.1", "1.3.0"}
	for i := 1; i < len(order); i++ {
		if kividbVersionRank(order[i-1]) >= kividbVersionRank(order[i]) {
			t.Fatalf("%s should rank below %s", order[i-1], order[i])
		}
	}
	for _, bad := range []string{"", "latest", "1.2", "1.2.x"} {
		if kividbVersionRank(bad) != -1 {
			t.Fatalf("%q should not read as a version", bad)
		}
	}
}

func TestVersionFloorModifier(t *testing.T) {
	existing := tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, map[string]tftypes.Value{})}
	run := func(config, state string, created bool) string {
		req := planmodifier.StringRequest{
			ConfigValue: types.StringValue(config),
			StateValue:  types.StringValue(state),
			PlanValue:   types.StringValue(config),
		}
		if created {
			req.State = existing
		} else {
			req.State = tfsdk.State{Raw: tftypes.NewValue(tftypes.Object{}, nil)}
			req.StateValue = types.StringNull()
		}
		res := &planmodifier.StringResponse{PlanValue: req.PlanValue}
		versionFloorModifier{}.PlanModifyString(context.Background(), req, res)
		return res.PlanValue.ValueString()
	}
	cases := []struct {
		name, config, state string
		created             bool
		want                string
	}{
		{"moved to a newer patch: keep it, no downgrade", "1.2.0", "1.2.1", true, "1.2.1"},
		{"asking for a newer release upgrades", "1.2.1", "1.2.0", true, "1.2.1"},
		{"same version: nothing to do", "1.2.1", "1.2.1", true, "1.2.1"},
		{"moved off an unsupported minor: keep it", "1.1.3", "1.2.1", true, "1.2.1"},
		{"create: the configured version", "1.2.1", "", false, "1.2.1"},
	}
	for _, c := range cases {
		if got := run(c.config, c.state, c.created); got != c.want {
			t.Errorf("%s: plan %q, want %q", c.name, got, c.want)
		}
	}
}

func TestKeepVersionFloorOnCreate(t *testing.T) {
	cases := []struct {
		name, wanted, runs, want string
		wantedNull               bool
	}{
		{name: "older configured, server on default", wanted: "1.2.0", runs: "1.2.2", want: "1.2.0"},
		{name: "same release", wanted: "1.2.2", runs: "1.2.2", want: "1.2.2"},
		{name: "rc configured, release runs", wanted: "1.3.0-rc6", runs: "1.3.0", want: "1.3.0-rc6"},
		{name: "server older than configured is reported as is", wanted: "1.3.0", runs: "1.2.2", want: "1.2.2"},
		{name: "not configured keeps the server value", wantedNull: true, runs: "1.2.2", want: "1.2.2"},
		{name: "unparseable configured value is left alone", wanted: "latest", runs: "1.2.2", want: "1.2.2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := instanceModel{KividbVersion: types.StringValue(c.runs)}
			wanted := types.StringValue(c.wanted)
			if c.wantedNull {
				wanted = types.StringNull()
			}
			keepVersionFloorOnCreate(&m, wanted)
			if got := m.KividbVersion.ValueString(); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestPlannedFromStateIfUnchanged(t *testing.T) {
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	null := tftypes.NewValue(tftypes.String, nil)
	state := map[string]tftypes.Value{"kividb_version": str("1.2.2"), "endpoint": str("redis://a:6379"), "status": str("running")}

	// The version floor planned the running release back; endpoint and status
	// were only made unknown by Terraform. They come back from state.
	plan := map[string]tftypes.Value{"kividb_version": str("1.2.2"), "endpoint": unknown, "status": unknown}
	config := map[string]tftypes.Value{"kividb_version": str("1.2.0"), "endpoint": null, "status": null}
	got, ok := plannedFromStateIfUnchanged(plan, state, config)
	if !ok || !got["endpoint"].Equal(state["endpoint"]) || !got["status"].Equal(state["status"]) {
		t.Fatalf("expected endpoint and status from state, got ok=%v %v", ok, got)
	}

	// A real change keeps the unknowns.
	plan2 := map[string]tftypes.Value{"kividb_version": str("1.3.0"), "endpoint": unknown, "status": unknown}
	if _, ok := plannedFromStateIfUnchanged(plan2, state, config); ok {
		t.Fatal("a version change must keep endpoint and status unknown")
	}

	// An unknown the configuration sets (it depends on another resource) is left alone.
	config3 := map[string]tftypes.Value{"kividb_version": str("1.2.0"), "endpoint": unknown, "status": null}
	if _, ok := plannedFromStateIfUnchanged(plan, state, config3); ok {
		t.Fatal("an attribute set from an unknown in config must stay unknown")
	}

	// Nothing unknown: nothing to do.
	if _, ok := plannedFromStateIfUnchanged(state, state, config); ok {
		t.Fatal("an identical plan needs no change")
	}
}
