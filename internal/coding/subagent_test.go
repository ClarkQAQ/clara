package coding

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCodeSubagentStructuredReply(t *testing.T) {
	base := t.TempDir()
	folder := filepath.Join(base, "child")
	if err := os.Mkdir(folder, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, folder, "value", "checked")
	var step atomic.Int32
	m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		n := int(step.Add(1))
		var names []string
		for _, item := range call.Tools {
			names = append(names, item.GetName())
		}
		output := strings.Join(taskToolOutputs(call.Prompt), "\n")
		switch n {
		case 1:
			return toolReply("codemode", map[string]string{"code": `return await tools.clara__subagent__spawn({name:"check", task:"Read value.", role:"explorer",location:{folder:"child"}, tools:["read"],once:true, schema:{type:"object",required:["ok"],properties:{ok:{type:"boolean"}}}})`}, n), nil
		case 2:
			policy := contextText(call.Prompt)
			if !strings.Contains(policy, folder) || !strings.Contains(policy, "# Structured result") || strings.Join(names, ",") != "codemode,read,reply" {
				t.Errorf("child workdir or reply missing: %v", names)
			}
			for _, marker := range []string{"# Command workflow", "# File search", "# Skills", "clara__terminal", "clara__subagent__spawn", "tools.shell", "<shell>"} {
				if strings.Contains(policy, marker) {
					t.Errorf("read-only child received %q", marker)
				}
			}
			return toolReply("read", map[string]string{"path": "value"}, n), nil
		case 3:
			if !strings.Contains(output, "checked") {
				t.Errorf("wrong child workspace: %s", output)
			}
			return toolReply("reply", map[string]bool{"ok": true}, n), nil
		case 4:
			if !strings.Contains(output, `"ok":true`) {
				t.Errorf("missing structured reply: %s", output)
			}
			if strings.Contains(strings.Join(names, ","), "reply") {
				t.Error("reply leaked into parent tools")
			}
			return demoText("Integrated."), nil
		}
		return nil, fmt.Errorf("unexpected model request %d", n)
	}}
	c, _ := testHost(t, base, m)
	finish(t, c, prompt.Execute, "Delegate.")
	if step.Load() != 4 {
		t.Fatalf("model requests: %d", step.Load())
	}
}

func TestCodeSubagentPolicyFollowsToolAndFolderUpdates(t *testing.T) {
	base := t.TempDir()
	writeTestFile(t, base, "child/AGENTS.md", "updated project instructions")
	installSkill(t, filepath.Join(base, "child", ".agents", "skills"), "inspect", "child-only workflow")
	installSkill(t, filepath.Join(base, ".agents", "skills"), "private", "parent-only discovery")
	var step atomic.Int32
	m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		policy := contextText(call.Prompt)
		switch n := int(step.Add(1)); n {
		case 1:
			if !strings.Contains(policy, "parent-only discovery") || !strings.Contains(policy, "tools.clara__subagent__spawn") {
				t.Error("missing parent skills or delegation policy")
			}
			return toolReply("codemode", map[string]string{"code": `
await tools.clara__subagent__spawn({name:"probe",task:"Answer from context.",tools:[],wait:true})
await tools.clara__subagent__update({name:"probe",location:{folder:"child"},tools:["files","read","clara"]})
return await tools.clara__subagent__send({to:"probe",message:"Inspect the child folder.",wait:true})`}, n), nil
		case 2:
			if len(call.Tools) != 0 || len(call.ScriptTools) != 0 {
				t.Errorf("answer-only child exposed %d direct and %d script tools", len(call.Tools), len(call.ScriptTools))
			}
			for _, marker := range []string{"<codemode>", "# Command workflow", "# File search", "# Skills", "parent-only discovery", "SSH", "<shell>", "<access>unrestricted", "clara__subagent", "clara__terminal"} {
				if strings.Contains(policy, marker) {
					t.Errorf("answer-only child received %q", marker)
				}
			}
			return demoText("Context checked."), nil
		case 3:
			for _, marker := range []string{"<codemode>", "# File search", "# Skills", "child-only workflow", "updated project instructions", "tools.fs_instructions", "clara__subagent__send"} {
				if !strings.Contains(policy, marker) {
					t.Errorf("updated child missing %q", marker)
				}
			}
			for _, marker := range []string{"# Command workflow", "clara__terminal", "clara__subagent__spawn", "SSH"} {
				if strings.Contains(policy, marker) {
					t.Errorf("updated child received %q", marker)
				}
			}
			var names []string
			for _, item := range call.Tools {
				names = append(names, item.GetName())
			}
			if strings.Join(names, ",") != "codemode,read" {
				t.Errorf("updated direct catalog %v", names)
			}
			return demoText("Updated scope checked."), nil
		case 4:
			if outputs := strings.Join(taskToolOutputs(call.Prompt), " "); !strings.Contains(outputs, "Updated scope checked.") {
				t.Errorf("missing child result: %s", outputs)
			}
			return demoText("Done."), nil
		default:
			return nil, fmt.Errorf("unexpected model request %d", n)
		}
	}}
	c, _ := testHost(t, base, m)
	finish(t, c, prompt.Plan, "Delegate a two-stage inspection.")
	if step.Load() != 4 {
		t.Fatalf("model requests: %d", step.Load())
	}
}

func TestCodeSubagentReplyOnly(t *testing.T) {
	var step atomic.Int32
	m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		switch n := int(step.Add(1)); n {
		case 1:
			return toolReply("codemode", map[string]string{"code": `return await tools.clara__subagent__spawn({name:"decide",task:"Return true.",tools:[],once:true,schema:{type:"object",required:["ok"],properties:{ok:{type:"boolean"}}}})`}, n), nil
		case 2:
			policy := contextText(call.Prompt)
			if len(call.Tools) != 1 || call.Tools[0].GetName() != "reply" || len(call.ScriptTools) != 0 {
				t.Error("structured answer-only task exposed additional tools")
			}
			if !strings.HasPrefix(policy, prompt.Base(prompt.Config{Subagent: true, Role: "general"})) || strings.Contains(policy, prompt.Default("base")) {
				t.Error("reply-only task did not get its own base instructions")
			}
			for _, marker := range []string{"<permissions_instructions>", "<tool_workflow>", "<context_instructions>", "# Delegation", "<shell>"} {
				if strings.Contains(policy, marker) {
					t.Errorf("reply-only policy included %q", marker)
				}
			}
			if !strings.Contains(policy, "# Structured result") || strings.Contains(policy, "codemode") || strings.Contains(policy, "# Skills") {
				t.Error("reply-only policy disagrees with tool catalog")
			}
			return toolReply("reply", map[string]bool{"ok": true}, n), nil
		case 3:
			if output := strings.Join(taskToolOutputs(call.Prompt), " "); !strings.Contains(output, `"ok":true`) {
				t.Errorf("reply failed: %s", output)
			}
			return demoText("Done."), nil
		default:
			return nil, fmt.Errorf("unexpected model request %d", n)
		}
	}}
	c, _ := testHost(t, t.TempDir(), m)
	finish(t, c, prompt.Execute, "Delegate a decision.")
	if step.Load() != 3 {
		t.Fatalf("model requests: %d", step.Load())
	}
}
