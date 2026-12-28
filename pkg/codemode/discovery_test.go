package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestDiscoverySignatures(t *testing.T) {
	tools := []Tool{
		{Name: "mcp__issues__find", Namespace: "mcp__issues", NamespaceDescription: "Issue tracker", Instructions: "Specify a repository.", Aliases: []string{"tickets"},
			Description:  "Find reported issues. Include the owner.",
			Schema:       json.RawMessage(`{"type":"object","required":["project"],"properties":{"project":{"type":"string","description":"Repository name."},"tags":{"type":"array","items":{"enum":["a","b"]}}}}`),
			OutputSchema: json.RawMessage(`{"properties":{"first":{"$ref":"#/$defs/item"},"rest":{"type":"array","items":{"$ref":"#/$defs/item"}}},"$defs":{"item":{"title":"Issue","properties":{"number":{"type":"integer"},"child":{"$ref":"#/$defs/item"}}}}}`)},
		{Name: "list-invoices", Namespace: "billing", Aliases: []string{"money"}, Description: "List invoices.",
			Schema: json.RawMessage(`{"properties":{"account-id":{"type":"string","pattern":"^a"},"metadata":{"type":"object","additionalProperties":{"type":"string"}}}}`)},
	}
	out, err := Run(t.Context(), Options{Tools: tools, Code: `
const ns = await describeNamespace("tickets")
if (ns.description !== "Issue tracker" || ns.tools[0] !== "mcp__issues__find") throw Error(JSON.stringify(ns))
if (await api("issues") !== await api("MCP/Issues")) throw Error("namespace spelling")
if (await api("billing.list-invoices") !== await api("list_invoices")) throw Error("tool spelling")
if ((await describeTool("list-invoices")) !== ALL_TOOLS[1].description) throw Error("declarations differ")
const invoices = await tools.billing.listInvoices()
if (invoices !== "list-invoices" || await tools.list_invoices() !== invoices) throw Error("wrong tool")
return [await api(["tickets","money"]), await describeTool("list_invoices")].join("\n")`,
		Call: func(_ context.Context, _, name string, _ json.RawMessage) (any, error) { return name, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"// mcp__issues\n// Specify a repository.", "project: string /* Repository name */", `tags?: ("a" | "b")[]`, "first?: Issue; rest?: Issue[]", "number?: number; child?: unknown", "tools.list_invoices(args:", `"account-id"?: string /* pattern "^a" */`, "Record<string, string>", "codemode tool declaration:", "declare const tools:"} {
		if !strings.Contains(out.Text, expected) {
			t.Fatalf("missing %q in %s", expected, out.Text)
		}
	}
	if strings.Count(out.Text, "type Issue = ") != 1 {
		t.Fatalf("duplicate declaration: %s", out.Text)
	}
}

func TestDiscoveryIndexAndRanking(t *testing.T) {
	var tools []Tool
	for i := range 100 {
		tools = append(tools, Tool{Name: fmt.Sprintf("large__method_%d", i), Description: "Inspect a customer record with all linked information."})
	}
	tools = append(tools, Tool{Name: "large__commit", Schema: json.RawMessage(`{"properties":{"options":{"$ref":"#/$defs/review"}},"$defs":{"review":{"description":"Reconciliation"},"unused":{"description":"Discarded"}}}`)},
		Tool{Name: "ci__deploy_release", Description: "Start a release."}, Tool{Name: "ci__check", Description: "Deploy, deploy and deploy."})
	result, err := Run(t.Context(), Options{Tools: tools, Code: `
const index = await api("large")
if (!index.includes("101 tools") || !index.includes("method_99") || index.includes("Promise<")) throw Error(index)
if (!(await api("method_99")).includes("tools.large__method_99(")) throw Error("index lookup")
if ((await searchTools("deploy",{limit:1}))[0].name !== "ci__deploy_release") throw Error("rank")
if ((await searchTools("Discarded")).length || (await searchTools("properties")).length) throw Error("unused definition")
if ((await searchTools("reconciliation"))[0].name !== "large__commit") throw Error("missing reference")
if ((await searchTools("record")).length !== 100) throw Error("partial results")
return await api({query:"record",limit:3})`})
	if err != nil || strings.Count(result.Text, "Promise<") != 2 || !strings.Contains(result.Text, "method_2() —") {
		t.Fatalf("search: %s, %v", result.Text, err)
	}
}

func TestToolViewAndErrors(t *testing.T) {
	tools := []Tool{{Name: "mcp__docs__web-search"}, {Name: "mcp__docs__name"}, {Name: "one-tool"}, {Name: "one_tool"}}
	call := func(_ context.Context, _, name string, _ json.RawMessage) (any, error) { return name, nil }
	for _, tc := range []struct {
		code, want string
		failed     bool
	}{
		{`return tools.mcp.docs === tools.mcp__docs`, "true", false},
		{`return await tools.MCP.Docs.webSearch()`, "mcp__docs__web-search", false},
		{`return await tools.mcp.docs.name()`, "mcp__docs__name", false},
		{`return await tools.oneTool()`, "one-tool", false},
		{`return tools.mcp.docs()`, "is a namespace", true},
		{`return tools.mcp.docs.search`, "Did you mean tools.mcp__docs.web_search?", true},
		{"// @options: {}\nthrow Error('bad')", "codemode.js:2:", true},
		{"const v = 1\nconst y = ;", "codemode.js:2:", true},
		{`const api = await api()`, "hides the global api", true},
		{`throw {code:7}`, `{"code":7}`, true},
		{`return 10n`, "TypeError", true},
		{`text(Infinity); return NaN`, "Infinity\n==> text 2/2 <==\nnull", false},
		{`image("https://example.com/a")`, "remote image", true},
		{`image({type:"text",data:"hello"})`, "image blocks", true},
		{`image([{type:"text",data:"hello"}])`, "image blocks", true},
		{`image("data:image/jpeg;base64;charset=binary,iVBORw0KGgo=");return "ok"`, "ok", false},
	} {
		result, err := Run(t.Context(), Options{Code: tc.code, Tools: tools, Call: call})
		if (err != nil) != tc.failed || !strings.Contains(result.Text, tc.want) {
			t.Errorf("%s: expected %q, got %q (%v)", tc.code, tc.want, result.Text, err)
		}
	}
}

func TestReplayClock(t *testing.T) {
	j := new(Journal)
	o := Options{ID: "clock", Code: `
const base=Date.now()
text(performance.now())
await tools.wait()
text([Date.now()-base,performance.now()])
await tools.wait()
return [Date.now()-base,performance.now()]`, Tools: []Tool{{Name: "wait"}}, Journal: j, Call: func(context.Context, string, string, json.RawMessage) (any, error) { return nil, ErrParked }}
	for i := range 2 {
		if _, err := Run(t.Context(), o); !errors.Is(err, ErrParked) {
			t.Fatal(err)
		}
		j = checkpoint(t, j)
		if err := j.Resolve(j.Calls[i].ID, true, nil); err != nil {
			t.Fatal(err)
		}
		j.Deliveries[i].At = j.StartedAt + int64(100-i)
		o.Journal = j
	}
	result, err := Run(t.Context(), o)
	if err != nil || !strings.Contains(result.Text, "\n0\n") || strings.Count(result.Text, "[100,100]") != 2 {
		t.Fatalf("%v: %s", err, result.Text)
	}
}

func TestReplayedRejectionData(t *testing.T) {
	var receipt *Journal
	opts := Options{Tools: []Tool{{Name: "inspect"}}, Code: `
try { await tools.inspect() }
catch (err) { return [err instanceof Error,err.message,err.structuredOutput] }`,
		Call: func(context.Context, string, string, json.RawMessage) (any, error) {
			return map[string]int{"code": 7}, errors.New("blocked")
		},
		Save: func(_ context.Context, j *Journal) error {
			if len(j.Deliveries) == 1 && j.Result == nil {
				receipt = checkpoint(t, j)
			}
			return nil
		},
	}
	first, err := Run(t.Context(), opts)
	if err != nil || first.Text != `[true,"blocked",{"code":7}]` || receipt == nil {
		t.Fatalf("rejection: %v, %s", err, first.Text)
	}
	again, err := Run(t.Context(), Options{Journal: receipt})
	if err != nil || again.Text != first.Text {
		t.Fatalf("replayed rejection: %v, %s", err, again.Text)
	}
}

func TestDiscoveryRetainsRelationshipsAndNullableResults(t *testing.T) {
	tools := []Tool{{
		Name: "inspect",
		Schema: json.RawMessage(`{"type":"object","properties":{
			"line":{"type":"integer","minimum":1},"byte":{"type":"integer","minimum":0},
			"ref":{"type":"string"},"limit":{"anyOf":[{"type":"integer","minimum":1},{"type":"null"}]}
		},"oneOf":[{"required":["line"]},{"required":["byte"]}],"dependentRequired":{"limit":["ref"]}}`),
		OutputSchema: json.RawMessage(`{"type":["array","null"],"items":{"type":["object","null"],"properties":{"row":{"type":"string"}}}}`),
	}}
	out, err := Run(t.Context(), Options{Tools: tools, Code: `return [await api("inspect"), await describeTool("inspect")].join("\n")`})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"line?: number /* minimum 1 */", "byte?: number /* minimum 0 */", "exactly one of line, byte", "limit requires ref", "limit?: number /* minimum 1 */ | null", "Promise<({ row?: string } | null)[] | null>"} {
		if strings.Count(out.Text, want) != 2 {
			t.Errorf("missing %q in declarations: %s", want, out.Text)
		}
	}
}
