package session

import (
	"reflect"
	"testing"
)

func TestPlanCellsPreserveFencedExamples(t *testing.T) {
	const example = "```xml\n<proposed_plan>\n# Example\n</proposed_plan>\n```"
	const body = "# Plan\n\n- Run verification."
	const text = "Before.\n\n" + example + "\n\n<proposed_plan>\r\n" + body + "\r\n</proposed_plan>\n\nAfter."
	want := []Cell{
		{Kind: "assistant", Text: "Before.\n\n" + example},
		{Kind: ProposedPlanKind, Text: body},
		{Kind: "assistant", Text: "After."},
	}
	if got := PlanCells(text, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("cells: %+v", got)
	}
	if got := CompletePlan(text); got != body {
		t.Fatalf("proposal outside the fence: %q", got)
	}
	if got := CompletePlan(example); got != "" {
		t.Fatalf("fenced example accepted as a proposal: %q", got)
	}
	for _, sample := range []string{
		example,
		"~~~md\n" + example + "\n~~~",
		"  ````md\n```\n<proposed_plan>\n# Example\n</proposed_plan>\n````",
		"    <proposed_plan>\n    # Example\n    </proposed_plan>",
		"\t<proposed_plan>\n\t# Example\n\t</proposed_plan>",
		"```xml\n<proposed_pl",
	} {
		for _, streaming := range []bool{false, true} {
			if got := PlanCells(sample, streaming); !reflect.DeepEqual(got, []Cell{{Kind: "assistant", Text: sample}}) {
				t.Errorf("example %q, streaming=%v: %+v", sample, streaming, got)
			}
		}
	}
	nested := "# Verification\n" + example + "\nCheck the output."
	if got := CompletePlan("<proposed_plan>\n" + nested + "\n</proposed_plan>"); got != nested {
		t.Fatalf("proposal around a fenced example = %q", got)
	}
}

func TestPlanCellsIgnoreNestedAndExtraCodeFences(t *testing.T) {
	const body = "# Plan\n\n```markdown\n# Target\n\n```sh\ngo test ./...\n```\n\n```sh\ngo vet ./...\n```\n```\n\n## Verify\n\n- Run `make check`."
	const text = "Planning preface.\n\n<proposed_plan>\n" + body + "\n</proposed_plan>"
	want := []Cell{
		{Kind: "assistant", Text: "Planning preface."},
		{Kind: ProposedPlanKind, Text: body},
	}
	if got := PlanCells(text, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("cells: %+v", got)
	}
	if got := CompletePlan(text); got != body {
		t.Fatalf("plan source: %q", got)
	}
}

func TestPlanPreviewDoesNotApproveMalformedBlocks(t *testing.T) {
	const open = "<proposed_plan>\n"
	const complete = open + "# Preview\n</proposed_plan>"
	preview := PlanCells(open+"# Preview\n</proposed_pl", true)
	if len(preview) != 1 || preview[0].Kind != ProposedPlanKind || preview[0].Text != "# Preview" {
		t.Fatalf("preview: %+v", preview)
	}
	for _, text := range []string{
		open + "# Preview",
		open + "\n</proposed_plan>",
		open + "# Example\n```xml\n</proposed_plan>",
		complete + "\n" + complete,
		complete + "\n" + open,
		open + complete,
		"Before <proposed_plan>\n# Preview\n</proposed_plan>",
	} {
		if got := CompletePlan(text); got != "" {
			t.Errorf("accepted %q as a plan: %q", text, got)
		}
		if got := PlanCells(text, false); len(got) != 1 || got[0].Kind != "assistant" {
			t.Errorf("malformed proposal was split into cards: %+v", got)
		}
	}
}
