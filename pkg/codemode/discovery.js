const identifier = /^[A-Za-z_$][A-Za-z0-9_$]*$/
const comment = text => text.replace(/\*\//g, "*\\/")
const firstSentence = text => text.split(/\.(?=\s)|\n/)[0] + (/\.\s/.test(text.split("\n")[0]) ? "." : "")
const isRecord = v => v !== null && typeof v === "object" && !Array.isArray(v)

function resolve(root, ref) {
  if (ref === "#") return root
  if (typeof ref !== "string" || !ref.startsWith("#/")) return
  let value = root
  for (const part of ref.slice(2).split("/")) {
    const key = part.replace(/~1/g, "/").replace(/~0/g, "~")
    if (!isRecord(value) && !Array.isArray(value) || !Object.hasOwn(value, key)) return
    value = value[key]
  }
  return value
}

function fieldNote(field, summary) {
  if (!isRecord(field)) return ""
  const notes = []
  if (typeof field.description === "string") notes.push(field.description.trim().replace(/\s+/g, " ").replace(/\.$/, ""))
  for (const key of ["minimum","maximum","exclusiveMinimum","exclusiveMaximum","minLength","maxLength","minItems","maxItems","format","pattern","default"]) {
    if (key in field) notes.push(key + " " + encode(field[key]))
  }
  let note = notes.join(", ")
  if (summary && note.length > 120) note = note.slice(0,119).trimEnd() + "…"
  return note ? " /* " + comment(note) + " */" : ""
}

function objectRules(schema) {
  const notes = []
  const fields = node => Array.isArray(node?.required) && node.required.join(" + ")
  if (fields(schema.not) && Object.keys(schema.not).length === 1) notes.push("cannot combine " + fields(schema.not))
  for (const [key, deps] of Object.entries(schema.dependentRequired ?? {})) {
    if (Array.isArray(deps)) notes.push(key + " requires " + deps.join(", "))
  }
  for (const key of ["oneOf","anyOf"]) {
    const parts = schema[key]
    if (Array.isArray(parts) && parts.length && parts.every(part => fields(part) && Object.keys(part).length === 1)) {
      notes.push((key === "oneOf" ? "exactly one of " : "at least one of ") + parts.map(fields).join(", "))
    }
  }
  if (fields(schema.if?.not) && fields(schema.then)) notes.push("without " + fields(schema.if.not) + " require " + fields(schema.then))
  return notes.length ? " /* " + comment(notes.join(". ")) + " */" : ""
}

function schemaType(root, types, summary, output) {
  const refs = new Set()
  const union = parts => parts.includes("unknown") ? "unknown" : [...new Set(parts)].join(" | ") || "never"
  function render(schema, depth) {
    if (schema === false) return "never"
    if (!isRecord(schema)) return "unknown"
    if (schema.$ref) {
      if (refs.has(schema.$ref)) return "unknown"
      refs.add(schema.$ref)
      const value = render(resolve(root, schema.$ref), depth)
      refs.delete(schema.$ref)
      return value
    }
    const sub = part => render(part, depth)
    if ("const" in schema) return encode(schema.const)
    if (Array.isArray(schema.enum)) return union(schema.enum.map(v => encode(v)))
    const {anyOf, oneOf, allOf, ...base} = schema
    const alternatives = anyOf ?? oneOf
    if (Array.isArray(alternatives) || Array.isArray(allOf)) {
      const parts = []
      if (schema.properties) parts.push(sub(base) + objectRules({anyOf, oneOf}))
      if (Array.isArray(alternatives)) parts.push(union(alternatives.map(part => sub(part) + fieldNote(part, summary))))
      if (Array.isArray(allOf)) parts.push(...allOf.map(sub))
      const known = parts.filter(v => v !== "unknown")
      if (known.length < 2) return known[0] ?? "unknown"
      return known.map(s => s.includes(" | ") ? "(" + s + ")" : s).join(" & ")
    }
    if (Array.isArray(schema.type)) return union(schema.type.map(type => sub({...schema, type})))
    if (schema.type === "array" || !schema.type && (schema.items || schema.prefixItems)) {
      const tuple = schema.prefixItems ?? (Array.isArray(schema.items) ? schema.items : null)
      if (Array.isArray(tuple)) return "[" + tuple.map(sub).join(", ") + "]"
      const element = sub(schema.items)
      return (/ [|&] /.test(element) ? "(" + element + ")" : element) + "[]"
    }
    if (schema.type === "object" || !schema.type && (schema.properties || "additionalProperties" in schema)) {
      const fields = Object.entries(schema.properties ?? {})
      if (!fields.length) {
        if (isRecord(schema.additionalProperties)) return "Record<string, " + render(schema.additionalProperties, depth + 1) + ">"
        return schema.properties && schema.additionalProperties !== true ? "{}" : "object"
      }
      if (summary && output && depth >= 2) return "{…}"
      const props = fields.map(([key, value]) => {
        const name = identifier.test(key) ? key : encode(key)
        const note = summary && output ? "" : fieldNote(value, summary)
        return name + (schema.required?.includes(key) ? "" : "?") + ": " + render(value, depth + 1) + note
      })
      const literal = "{ " + props.join("; ") + " }" + objectRules(schema)
      const title = schema.title
      if (depth > 0 && types && !summary && typeof title === "string" && identifier.test(title)) {
        if (!types.has(title)) types.set(title, literal)
        if (types.get(title) === literal) return title
      }
      return literal
    }
    if (schema.type === "integer") return "number"
    return ["string","number","boolean","null"].includes(schema.type) ? schema.type : "unknown"
  }
  return render(root, 0)
}

function declaration(t, types, summary) {
  const input = schemaType(t.schema, types, summary, false)
  const output = schemaType(t.outputSchema, types, summary, true)
  return t.js + "(args: " + input + "): Promise<" + output + ">;"
}

function sample(t) {
  if (!t.sample) t.sample = (t.description ?? "").trim() + "\n\ncodemode tool declaration:\n\x60\x60\x60ts\ndeclare const tools: { " + declaration(t) + " };\n\x60\x60\x60"
  return t.sample
}

function signature(t, types, detail = "full") {
  let body = (t.description ?? "").trim()
  if (detail === "summary" || detail === "hit" && body.length > 600) {
    const first = firstSentence(body)
    if (first.length < body.length) body = first + " …"
  }
  const doc = body.split(/\r?\n/).filter(Boolean).map(line => "// " + comment(line))
  return [...doc, "tools." + declaration(t, types, detail !== "full")].join("\n")
}

function findNamespaces(name) {
  if (typeof name !== "string") throw new TypeError("expected a namespace name")
  const key = lookup(name)
  return [...namespaces.values()].filter(ns => [ns.name, ...ns.aliases].some(alias => lookup(alias) === key))
}

async function describeNamespace(name) {
  const ns = findNamespaces(name)[0]
  if (!ns) return
  const result = {name: ns.name, tools: ns.tools.map(t => t.js)}
  if (ns.instructions) result.instructions = ns.instructions
  if (ns.description) result.description = ns.description
  return result
}

function findTools(name) {
  if (typeof name !== "string") throw new TypeError("expected a tool name")
  const key = lookup(name)
  const exact = catalog.filter(t => lookup(t.js) === key)
  if (exact.length) return exact
  const prefixed = catalog.filter(t => t.namespace && lookup(t.namespace) + "__" + lookup(t.js) === key)
  return prefixed.length ? prefixed : catalog.filter(t => lookup(t.js).endsWith("__" + key))
}

async function describeTool(name) {
  if (entries.has(name)) return sample(entries.get(name))
  const tools = findTools(name)
  if (tools.length === 1) return sample(tools[0])
}

function searchText(t) {
  if (t.words) return t.words
  const seen = new Set()
  const parts = [t.description ?? ""]
  function collect(schema) {
    if (!isRecord(schema) || seen.has(schema)) return
    seen.add(schema)
    if (schema.$ref) collect(resolve(t.schema, schema.$ref))
    if (schema.description) parts.push(schema.description)
    for (const [key, value] of Object.entries(schema.properties ?? {})) {
      parts.push(key)
      collect(value)
    }
    collect(schema.items)
    for (const group of [schema.anyOf, schema.oneOf, schema.allOf, schema.prefixItems]) if (Array.isArray(group)) group.forEach(collect)
  }
  collect(t.schema)
  return t.words = tokens(parts.join(" "))
}

function tokens(s) {
  const words = s.normalize("NFC").replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2").toLowerCase().match(/[a-z0-9]+|[\p{L}\p{M}\p{N}]+/gu) ?? []
  return words.filter(w => !/^(a|an|and|are|as|at|be|by|for|from|in|is|it|of|on|or|that|the|this|to|with)$/.test(w))
    .map(w => {
      if (!/^[a-z0-9]+$/.test(w) || w.length < 4) return w
      if (w.length > 4 && w.endsWith("ies")) return w.slice(0,-3) + "y"
      if (w.length > 4 && /(ch|sh|ss|x|z)es$/.test(w)) return w.slice(0,-2)
      return w.endsWith("ss") ? w : w.replace(/s$/, "")
    })
}

function ranked(query, {namespace, limit} = {}) {
  if (typeof query !== "string") throw new TypeError("searchTools() expects a query string")
  if (limit != null && (!Number.isInteger(limit) || limit <= 0)) throw new TypeError("limit must be a positive integer")
  const group = namespace == null ? null : findNamespaces(namespace)
  const words = [...new Set(tokens(query))]
  const docs = catalog.filter(t => namespace == null || group.some(ns => ns.name === t.namespace)).map(t => {
    const content = searchText(t)
    const name = tokens(t.js)
    const ns = namespaces.get(t.namespace)
    const context = group || !ns ? [] : tokens([ns.name, ns.description, ns.instructions].join(" "))
    const local = tokens(t.js.split("__").at(-1))
    const exact = lookup(t.js) === lookup(query) || lookup(t.js).endsWith("__" + lookup(query))
    const hits = words.map(w => ({
      count: content.filter(x => x === w || (/[^\x00-\x7f]/.test(w) && x.includes(w))).length,
      weight: (name.includes(w) ? 3 : 0) + (context.includes(w) ? 0.5 : 0)
    }))
    return {t, hits, exact, length: content.length, bonus: local.length && local.every(w => words.includes(w))}
  })
  const mean = docs.reduce((n, d) => n + d.length, 0) / docs.length || 1
  const idf = words.map((_, i) => {
    const count = docs.filter(d => d.hits[i].count || d.hits[i].weight).length
    return Math.log((docs.length + 1) / (count + 0.5))
  })
  for (const d of docs) {
    d.coverage = 0
    d.score = 0
    d.hits.forEach(({count, weight}, i) => {
      if (weight || count) d.coverage++
      d.score += idf[i] * (weight + 2.2 * count / (count + 0.3 + 0.9 * d.length / mean) + (d.bonus ? 1 : 0))
    })
  }
  const items = docs.filter(d => d.coverage || d.exact).sort((a, b) =>
    b.exact - a.exact || b.coverage - a.coverage || b.score - a.score)
  return items.slice(0, limit ?? items.length).map(d => d.t)
}

async function searchTools(query, options) {
  return ranked(query, options ?? {}).map(t => ({name: t.js, description: sample(t)}))
}

async function api(...requests) {
  const shown = new Set()
  const blocks = []
  let types = new Map()
  function heading(ns) {
    if (!ns || shown.has(ns.name)) return ""
    const note = ns.instructions?.replace(/\s+/g, " ").trim()
    const title = "// " + ns.name
    if (!note) return title
    if (note.length > 400) return title + " (instructions: describeNamespace(" + encode(ns.name) + "))"
    return title + "\n// " + comment(note)
  }
  function show(t, detail) {
    const header = heading(namespaces.get(t.namespace))
    if (header) {
      shown.add(t.namespace)
      blocks.push(header)
    }
    blocks.push(signature(t, types, detail))
  }
  function namespace(ns, fullOnly = false) {
    const header = heading(ns)
    for (const detail of ["full","summary"]) {
      const draft = new Map(types)
      let text = header
      for (const tool of ns.tools) {
        text += (text ? "\n" : "") + signature(tool, draft, detail)
        if (text.length > 6000) break
      }
      if (text.length <= 6000) {
        types = draft
        shown.add(ns.name)
        blocks.push(text)
        return true
      }
      if (fullOnly) return false
    }
    shown.add(ns.name)
    const prefix = ns.tools[0].prefix
    const grouped = ns.tools.every(t => t.js.startsWith(prefix))
    const names = ns.tools.map(t => grouped ? t.js.slice(prefix.length) : t.js)
    const call = grouped ? ", called as tools." + prefix + "<name>(args)" : ""
    const examples = names.slice(0, 2).map(name => encode(name)).join(", ")
    if (header) blocks.push(header)
    blocks.push("// " + names.length + " tools" + call + ". Signatures, several names at once: api(" + examples +
      "); search: api({ query: \"what you want to do\", namespace: " + encode(ns.name) + " }).", names.join(", "))
  }
  function search(query, options = {}) {
    const hits = ranked(query, options)
    const where = options.namespace ? " in " + options.namespace : ""
    if (!hits.length) {
      blocks.push("// nothing matches " + encode(query) + where)
      return
    }
    blocks.push("// best matches for " + encode(query) + where)
    for (const [i,t] of hits.entries()) {
      if (i < 2) show(t, "hit")
      else {
        const props = Object.keys(t.schema?.properties ?? {}).map(k => k + (t.schema.required?.includes(k) ? "" : "?"))
        blocks.push(t.js + "(" + props.join(", ") + ") — " + firstSentence(t.description ?? ""))
      }
    }
    if (hits.length > 2) blocks.push('// full signatures: api("<name>")')
  }
  if (!requests.length) {
    for (const t of catalog) if (!t.namespace) show(t)
    for (const ns of namespaces.values()) namespace(ns)
  }
  for (const req of requests.flat()) {
    if (isRecord(req)) {
      const query = typeof req.query === "string" ? req.query.trim() : ""
      const name = typeof req.namespace === "string" ? req.namespace : undefined
      const groups = name === undefined ? [] : findNamespaces(name)
      if (name !== undefined && !groups.length) blocks.push("// no namespace named " + encode(name))
      else if (query) {
        if (req.limit == null && groups.length === 1 && namespace(groups[0], true)) continue
        search(query, {namespace: name, limit: req.limit > 0 ? Math.ceil(req.limit) : undefined})
      }
      else if (groups.length) groups.forEach(ns => namespace(ns))
      else blocks.push("// api() takes tool and namespace names, { query, namespace?, limit? } and { namespace }")
      continue
    }
    const name = String(req)
    const groups = findNamespaces(name)
    if (groups.length) groups.forEach(ns => namespace(ns))
    else {
      const found = findTools(name)
      if (found.length) found.forEach(t => show(t))
      else {
        blocks.push("// no namespace or tool named " + encode(name) + "; searching instead")
        search(name)
      }
    }
  }
  return [...types].map(([name, value]) => "type " + name + " = " + value + ";\n").concat(blocks).join("\n")
}

const exposed = {
  tools: toolView(""), ALL_TOOLS: Object.freeze(allTools), api, searchTools, describeTool, describeNamespace,
  store, load: key => get(keyOf(key)), image, console: Object.freeze(console),
  text: value => emit("text", format(value)), exit: finish, performance: Object.freeze({now: elapsed})
}
for (const [name, value] of Object.entries(exposed)) Object.defineProperty(globalThis, name, {value, enumerable: true})
return returned
