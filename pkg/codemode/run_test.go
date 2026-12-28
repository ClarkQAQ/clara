package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func checkpoint(t *testing.T, j *Journal) *Journal {
	t.Helper()
	data, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	var restored Journal
	if err = json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	return &restored
}

func TestDeterminism(t *testing.T) {
	var writes atomic.Int32
	var saved *Journal
	release := make(chan struct{})
	opts := Options{ID: "job", Timeout: time.Minute, Parallel: 2, Tools: []Tool{{Name: "read"}, {Name: "write"}}, Code: `
const begin=Date.now(), order=[]
const results=await Promise.all(["a","b"].map(async key=>{
  const value=await tools.read({key})
  order.push(value)
  return value
}))
const args={begin,end:Date.now(),seed:Math.random(),order,results,content:"<b> & 中文"}
text(args)
await tools.write(args)
store("result",args)
return Math.random()`,
		Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) {
			switch id {
			case "job/c1":
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return "a", nil
			case "job/c2":
				return "b", nil
			case "job/c3":
				if name != "write" || !strings.Contains(string(args), `"order":["b","a"]`) {
					return nil, fmt.Errorf("unexpected %s(%s)", name, args)
				}
				writes.Add(1)
				return "ok", nil
			}
			return nil, fmt.Errorf("unexpected call: %s", id)
		},
		Save: func(ctx context.Context, j *Journal) error {
			if len(j.Deliveries) == 1 && len(j.Calls) == 2 {
				close(release)
			}
			if len(j.Deliveries) == 3 && j.Result == nil {
				saved = checkpoint(t, j)
			}
			return nil
		}}
	first, err := Run(t.Context(), opts)
	if err != nil {
		t.Fatalf("%v: %s", err, first.Text)
	}
	if writes.Load() != 1 || saved == nil || len(first.Store) == 0 {
		t.Fatalf("first: %+v", first)
	}
	opts.Journal = saved
	opts.Tools = nil
	opts.Save = nil
	again, err := Run(t.Context(), opts)
	if err != nil || writes.Load() != 1 || first.Text != again.Text || !reflect.DeepEqual(first.Store, again.Store) {
		t.Fatalf("replay: %v\nfirst=%s\nagain=%s", err, first.Text, again.Text)
	}
}

func TestScriptGlobals(t *testing.T) {
	opts := Options{Code: `
const {tools:names}=await describeNamespace("github")
const desc=await describeTool("github.list")
const entry=await api("MCP.GitHub")
const found=await searchTools("issues",{namespace:"github"})
if(names.length!==1 || names[0]!==found[0].name || ALL_TOOLS.length!==1) throw Error("missing tool")
if(!entry.includes("List issues") || !desc.includes("path: string") || !entry.includes("count: number")) throw Error(entry)
const a=await tools.MCP.GitHub.list({path:"a"})
const b=await tools.mcp__github__list({path:"b"})
store("k",{a,b})
const old=load("k")
old.a=0
text(load("k"))
console.warn("log",42)
image("data:image/png;base64,iVBORw0KGgo=")
image({type:"image",data:"iVBORw0KGgo="})
store("old",undefined)
return typeof models`, Store: map[string]json.RawMessage{"old": json.RawMessage("1")}, Tools: []Tool{
		{Name: "mcp__github__list", Description: "List issues", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`), OutputSchema: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"]}`)},
		{Name: "codemode"}, {Name: "handoff"},
	}, Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) { return args, nil }}
	r, err := Run(t.Context(), opts)
	if err != nil {
		t.Fatalf("%v\n%s", err, r.Text)
	}
	if len(r.Images) != 1 || r.Images[0].MimeType != "image/png" || len(r.Calls) != 2 || len(r.Store) != 1 || len(r.Writes) != 2 || !strings.Contains(r.Text, `{"a":{"path":"a"},"b":{"path":"b"}}`) || !strings.Contains(r.Text, "undefined\n<console_output>\nlog 42") {
		t.Fatalf("%+v", r)
	}
}

func TestScriptEnd(t *testing.T) {
	for _, tc := range []struct {
		code, want string
		failed     bool
	}{
		{`text("start");store("key",1);exit();text("after exit")`, "start", false},
		{`text("start");store("key",1);throw Error("oops")`, "start\nScript error: Error: oops", true},
		{`await new Promise(()=>{})`, "promise", true},
		{`return await Promise.allSettled([tools.fail()]).then(([r])=>r.reason.message)`, "bad", false},
		{`return await tools.fail()`, "bad", true},
		{`text("start");tools.fail()`, "start", false},
	} {
		r, err := Run(t.Context(), Options{Code: tc.code, Tools: []Tool{{Name: "fail"}}, Call: func(context.Context, string, string, json.RawMessage) (any, error) { return nil, errors.New("bad") }})
		if (err != nil) != tc.failed || (err != nil) != (r.Store == nil) || !strings.Contains(r.Text, tc.want) || strings.Contains(r.Text, "after exit") {
			t.Errorf("%s: %v %+v", tc.code, err, r)
		}
	}
}

func TestJournalRecovery(t *testing.T) {
	var written atomic.Int32
	interrupted := errors.New("process went away")
	var saved *Journal
	opts := Options{
		ID: "batch", Code: `for(let n=1;n<=10;n++) await tools.write({n});store("finished",true);return "ready"`,
		Tools: []Tool{{Name: "write"}},
		Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) {
			n := written.Add(1)
			if id != fmt.Sprintf("batch/c%d", n) || string(args) != fmt.Sprintf(`{"n":%d}`, n) {
				return nil, fmt.Errorf("duplicate or unexpected write: %s", id)
			}
			return n, nil
		},
		Save: func(ctx context.Context, j *Journal) error {
			if len(j.Deliveries) == 6 && len(j.Calls) == 6 {
				saved = checkpoint(t, j)
				return interrupted
			}
			return nil
		},
	}
	if _, err := Run(t.Context(), opts); !errors.Is(err, interrupted) || written.Load() != 6 {
		t.Fatalf("expected six writes: %d, %v", written.Load(), err)
	}
	opts.Journal = saved
	opts.Save = nil
	r, err := Run(t.Context(), opts)
	if err != nil || r.Text != "ready" || written.Load() != 10 {
		t.Fatalf("bad resume: %d %v %s", written.Load(), err, r.Text)
	}
	opts.Journal = checkpoint(t, saved)
	r, err = Run(t.Context(), opts)
	if err != nil || string(r.Store["finished"]) != "true" || written.Load() != 10 {
		t.Fatalf("reran completed script: %v %+v", err, r)
	}
}

func TestCompletedJournalRoundTrip(t *testing.T) {
	const body = `
await tools.inspect()
store("new", "written".repeat(100))
store("null", null)
store("old", undefined)
return "output".repeat(100)`
	for _, tc := range []struct{ name, code string }{
		{"full", body},
		{"preview", "// @options: {\"max_output_tokens\": 3}\n" + body},
		{"failed", `await tools.inspect(); throw Error("failure")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var saved []byte
			j := new(Journal)
			first, err := Run(t.Context(), Options{
				Code: tc.code, Journal: j, Tools: []Tool{{Name: "inspect"}},
				Store: map[string]json.RawMessage{"kept": json.RawMessage(`"original-value"`), "old": json.RawMessage("1")},
				Call: func(context.Context, string, string, json.RawMessage) (any, error) {
					return "receipt-value", nil
				},
				Save: func(_ context.Context, state *Journal) error {
					var err error
					saved, err = json.Marshal(state)
					return err
				},
			})
			if (err != nil) != (tc.name == "failed") || j.Result == nil || !reflect.DeepEqual(*j.Result, first) {
				t.Fatalf("completed result: %v, %+v", err, j.Result)
			}
			markers := []string{"receipt-value", "original-value", first.Text}
			if err == nil {
				markers = append(markers, strings.Repeat("written", 100))
			}
			for _, marker := range markers {
				encoded, _ := json.Marshal(marker)
				if n := strings.Count(string(saved), string(encoded)); n != 1 {
					t.Fatalf("expected a single copy of %q, got %d", marker, n)
				}
			}
			type legacyJournal Journal
			legacy, marshalErr := json.Marshal(legacyJournal(*j))
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			for _, data := range [][]byte{saved, legacy} {
				var restored Journal
				if err := json.Unmarshal(data, &restored); err != nil {
					t.Fatal(err)
				}
				again, runErr := Run(t.Context(), Options{Journal: &restored})
				if fmt.Sprint(runErr) != fmt.Sprint(err) || !reflect.DeepEqual(first, again) {
					t.Fatalf("reopened: %v, %+v", runErr, again)
				}
			}
		})
	}
}

func TestRecoveryBoundaries(t *testing.T) {
	var queued, running *Journal
	opts := Options{ID: "job", Code: `return await tools.send({value:"x"})`, Tools: []Tool{{Name: "send"}},
		Save: func(ctx context.Context, j *Journal) error {
			if len(j.Calls) == 0 {
				return nil
			}
			switch j.Calls[0].Status {
			case "queued":
				queued = checkpoint(t, j)
			case "running":
				running = checkpoint(t, j)
			}
			return nil
		},
		Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) { return "sent", nil },
	}
	if _, err := Run(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	opts.Save = nil
	opts.Journal = queued
	r, err := Run(t.Context(), opts)
	if err != nil || r.Text != "sent" {
		t.Fatalf("queued: %+v %v", r, err)
	}
	opts.Call = nil
	opts.Journal = running
	if _, err = Run(t.Context(), opts); !errors.Is(err, ErrUncertain) || running.Result != nil {
		t.Fatalf("missing receipt: %v", err)
	}
	for _, mutate := range []func(*Journal){
		func(j *Journal) { j.Code = "return 3" },
		func(j *Journal) { j.Seed++ },
		func(j *Journal) { j.Tools[0].Description = "new" },
		func(j *Journal) { j.Calls[0].Args = json.RawMessage(`{}`) },
		func(j *Journal) { j.Calls[0].Name = "other" },
		func(j *Journal) { j.Calls[0].Status = "ok" },
		func(j *Journal) { j.Calls[0].Issued++ },
		func(j *Journal) { j.Deliveries = []Delivery{{Index: 99}} },
	} {
		opts.Journal = checkpoint(t, running)
		mutate(opts.Journal)
		if _, err = Run(t.Context(), opts); !errors.Is(err, ErrDiverged) {
			t.Errorf("accepted invalid journal: %+v, %v", opts.Journal, err)
		}
	}
	opts.Journal = running
	if err = running.Resolve("job/c1", "confirmed", nil); err != nil {
		t.Fatal(err)
	}
	r, err = Run(t.Context(), opts)
	if err != nil || r.Text != "confirmed" {
		t.Fatalf("confirmed: %+v %v", r, err)
	}
}

func TestParkResumeAndStop(t *testing.T) {
	ctx := t.Context()
	j := new(Journal)
	opts := Options{ID: "park", Code: `
store("before","work")
const [answer,count]=await Promise.all([tools.ask(),tools.read()])
text(answer+count)
await tools.reply()
throw Error("should never execute")`,
		Journal: j, Parallel: 1, Tools: []Tool{{Name: "ask"}, {Name: "read"}, {Name: "reply"}},
		Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) {
			switch name {
			case "ask":
				return nil, ErrParked
			case "read":
				return 3, nil
			case "reply":
				return "ok", ErrStop
			default:
				return nil, errors.New("unexpected")
			}
		}}
	r, err := Run(ctx, opts)
	if !errors.Is(err, ErrParked) || j.Result != nil || len(j.Deliveries) != 1 || r.Store != nil || j.Calls[0].Status != "parked" {
		t.Fatalf("park: %+v %v", r, err)
	}
	opts.Journal = checkpoint(t, j)
	opts.Recover = func(ctx context.Context, c Call) (any, error) {
		if c.ID != "park/c1" || c.Status != "parked" {
			return nil, errors.New("wrong call")
		}
		return "v", nil
	}
	r, err = Run(ctx, opts)
	if err != nil || r.Text != "v3" || !r.Stopped || string(r.Store["before"]) != `"work"` {
		t.Fatalf("wakeup: %+v %v", r, err)
	}
}

func TestScriptCancellation(t *testing.T) {
	t.Run("JS", func(t *testing.T) {
		_, err := Run(t.Context(), Options{Code: `// @options: {"timeout_ms":20}
for (;;) {}`})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected timeout, got %v", err)
		}
	})
	t.Run("while waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var stopped atomic.Bool
		j := new(Journal)
		r, err := Run(ctx, Options{Code: `await tools.wait()`, Tools: []Tool{{Name: "wait"}}, Journal: j,
			Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) {
				cancel()
				<-ctx.Done()
				stopped.Store(true)
				return nil, ctx.Err()
			}})
		if !errors.Is(err, context.Canceled) || !stopped.Load() || j.Result == nil {
			t.Fatalf("cancel: %+v %v %v", r, err, stopped.Load())
		}
		if _, err := Run(t.Context(), Options{Journal: j}); err == nil {
			t.Fatal("resumed explicitly stopped script")
		}
	})
	t.Run("unawaited", func(t *testing.T) {
		ready := make(chan struct{})
		var cancelled atomic.Bool
		r, err := Run(t.Context(), Options{ID: "user", Code: `tools.wait(); return await tools.fast()`, Tools: []Tool{{Name: "wait"}, {Name: "fast"}}, Parallel: 2,
			Call: func(ctx context.Context, id, name string, args json.RawMessage) (any, error) {
				if name == "fast" {
					<-ready
					return "done", nil
				}
				close(ready)
				<-ctx.Done()
				cancelled.Store(true)
				return nil, ctx.Err()
			}})
		if err != nil || !cancelled.Load() || r.Text != "done" || r.Calls[0].Status != "cancelled" {
			t.Fatalf("unfinished: %+v %v", r, err)
		}
	})
}

func TestScriptOptions(t *testing.T) {
	for _, code := range []string{"", "// @options: {}", "// @options: true\nreturn 1", "// @options: {\"timeout_ms\":0}\nreturn 1", "// @options: {\"max_output_tokens\":-1}\nreturn 1", "// @options: {\"unknown\":false}\nreturn 1", "text(1)\n // @options: {}"} {
		if _, err := Run(t.Context(), Options{Code: code}); err == nil {
			t.Errorf("accepted: %s", code)
		}
	}
	for _, tc := range []struct {
		limit int
		want  string
	}{{1, "ab…[2 characters omitted]…中文"}, {2, "abcdef"}, {0, "…[6 characters omitted]…"}} {
		body := "abcdef"
		if tc.limit == 1 {
			body = "abcd中文"
		}
		src := fmt.Sprintf("// @options: {\"max_output_tokens\":%d}\nreturn %q", tc.limit, body)
		r, err := Run(t.Context(), Options{Code: src})
		if err != nil || r.Text != body || r.Preview != tc.want || r.MaxOutputTokens == nil || *r.MaxOutputTokens != tc.limit {
			t.Errorf("%+v %v", r, err)
		}
	}
}

func TestImageSelectionAndReferences(t *testing.T) {
	result, err := Run(t.Context(), Options{Code: `
const first = {type: "image", reference: "one"}
const second = {type: "image", reference: "two"}
image(first)
image(first)
image({type:"image",data:"iVBORw0KGgo="})
image(second)
image(second)
`})
	if err != nil || !reflect.DeepEqual(result.Images, []Image{{Reference: "one"}, {Data: "iVBORw0KGgo=", MimeType: "image/png"}, {Reference: "two"}}) {
		t.Fatalf("selected image blocks: %+v, %v", result.Images, err)
	}
}

func TestImageOffsetsSurvivePreviewAndReplay(t *testing.T) {
	var journal Journal
	const script = `// @options: {"max_output_tokens":12}
const pic = {type:"image", data:"iVBORw0KGgo="}
image({type:"image", reference:"first"})
text("甲")
image(pic)
text("中".repeat(80))
image([pic, {type:"image", reference:"middle"}])
text("乙")
image({type:"image", reference:"last"})
`
	result, err := Run(t.Context(), Options{Code: script, Journal: &journal})
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []struct {
		text    string
		offsets []int
	}{
		{result.Text, result.ImageOffsets},
		{result.Preview, result.PreviewImageOffsets},
	} {
		want := []int{0, strings.Index(output.text, "甲") + len("甲"), strings.Index(output.text, "\n==> text 3/3"), len(output.text)}
		if !reflect.DeepEqual(output.offsets, want) || len(result.Images) != len(want) {
			t.Fatalf("offsets %v, want %v in %q", output.offsets, want, output.text)
		}
	}
	restored, err := Run(t.Context(), Options{Journal: checkpoint(t, &journal)})
	if err != nil || !reflect.DeepEqual(restored.ImageOffsets, result.ImageOffsets) ||
		!reflect.DeepEqual(restored.PreviewImageOffsets, result.PreviewImageOffsets) {
		t.Fatalf("replayed positions: %+v, %v", restored, err)
	}
}

func TestOrderedFinalToolSurvivesResume(t *testing.T) {
	interrupted := errors.New("checkpoint")
	var saved *Journal
	var reads, reports atomic.Int32
	opts := Options{
		ID: "check", Code: `return await Promise.allSettled([
			tools.read(), tools.submit({valid:false}), tools.submit({valid:true}), tools.submit({valid:true}), tools.read()
		])`,
		Tools: []Tool{{Name: "read"}, {Name: "submit"}}, FinalTool: "submit",
		Call: func(_ context.Context, id, name string, args json.RawMessage) (any, error) {
			if name == "read" {
				return reads.Add(1), nil
			}
			reports.Add(1)
			if string(args) == `{"valid":false}` {
				return nil, errors.New("invalid")
			}
			return id, ErrStop
		},
		Save: func(_ context.Context, j *Journal) error {
			if len(j.Deliveries) == 1 {
				saved = checkpoint(t, j)
				return interrupted
			}
			return nil
		},
	}
	if _, err := Run(t.Context(), opts); !errors.Is(err, interrupted) || reads.Load() != 1 || reports.Load() != 0 {
		t.Fatalf("read=%d reports=%d err=%v", reads.Load(), reports.Load(), err)
	}
	got, err := Run(t.Context(), Options{Journal: saved, Call: opts.Call})
	if err != nil || !got.Stopped || reads.Load() != 1 || reports.Load() != 2 || !got.Calls[2].Stopped || got.Calls[3].Status != "cancelled" {
		t.Fatalf("read=%d reports=%d result=%+v err=%v", reads.Load(), reports.Load(), got, err)
	}
}

func TestImageOutputChannels(t *testing.T) {
	const data = "iVBORw0KGgo="
	const setup = `const pic={type:"image",data:"iVBORw0KGgo=",mimeType:"image/png",note:"scan"}
const ref={type:"image",reference:"sealed-value",text:"opened"}
const url="data:image/png;base64,"+pic.data
`
	inline := Image{Data: data, MimeType: "image/png", Note: "scan"}
	cloud := Image{Reference: "sealed-value"}
	for _, tc := range []struct {
		code string
		want []Image
		text string
	}{
		{`return pic`, []Image{inline}, ""},
		{`return ref`, []Image{cloud}, ""},
		{`return {image_url:url}`, []Image{{Data: data, MimeType: "image/png"}}, ""},
		{`image([pic,ref,url,{...pic,note:"duplicate"}])`, []Image{inline, cloud}, ""},
		{`return {content:[{type:"text",text:"summary"},pic,ref,pic]}`, []Image{inline, cloud}, "summary"},
		{`image(ref); text(pic.note); image(pic); return pic`, []Image{cloud, inline}, "scan"},
		{`console.log(pic,ref); text({inner:[pic,ref,url]})`, nil, "image(block)"},
		{`store("pic",pic); return load("pic")`, []Image{inline}, ""},
		{`return {type:"image",title:"metadata only"}`, nil, "metadata only"},
	} {
		got, err := Run(t.Context(), Options{Code: setup + tc.code})
		if err != nil || !reflect.DeepEqual(got.Images, tc.want) || !strings.Contains(got.Text, tc.text) || strings.Contains(got.Text, data) || strings.Contains(got.Text, "sealed-value") {
			t.Errorf("%s: %v, images=%+v output=%q", tc.code, err, got.Images, got.Text)
		}
	}
}
