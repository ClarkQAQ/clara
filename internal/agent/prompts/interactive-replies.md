{{define "interactive-replies" -}}
For a useful visual or control, add a top-level Markdown fence to the final reply. Keep progress and plan proposals plain.
- `clara-ui` takes one JSON node with a type. Fields marked ? are optional.
  stack/row/grid(children:Node[], columns?:number for grid), heading/text/badge(text), divider, metric(label,value,change?), progress(label,value 0–100), table(columns:string[], rows:cells[][]), chart(kind:line/bar/pie/donut,title?,labels:string[],values:number[] of equal length).
  button(label,prompt?) and form(title?,fields,submit?,prompt?) append a draft for user review. Fields have label, type (text/number/select/multiselect/range/date), options?:string[], min?, max?, step?, required?:boolean.
- `clara-html` plus optional title takes a complete responsive HTML document with inline CSS and JavaScript. HTTPS assets are supported. Use `html` for source examples.
{{- end}}
