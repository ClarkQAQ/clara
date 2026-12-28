"use strict"

Math.random = random
Object.freeze(Math)
delete globalThis.WeakRef
delete globalThis.FinalizationRegistry

const encode = JSON.stringify
const imageURL = value => typeof value === "string" && /^data:image\/[^,]*;base64,/i.test(value)
function picture(value) {
  if (typeof value === "string") return imageURL(value)
  if (!value || typeof value !== "object") return false
  return value.type === "image" && (typeof value.data === "string" || typeof value.reference === "string") || imageURL(value.image_url)
}

// Keep real blocks available to tools and store(). Only format model-visible output.
const imageHint = "[image omitted from text — use image(block)]"
const printable = (_, value) => picture(value) ? imageHint : value
const format = value => {
  if (picture(value)) return imageHint
  if (value === null || typeof value !== "object" && typeof value !== "function") return String(value)
  return encode(value, printable) ?? String(value)
}

function returned(value, rejected) {
  if (rejected) return format(value)
  if (picture(value)) {
    image(value)
    return
  }
  const json = encode(value, (_, part) => {
    if (!picture(part)) return part
    image(part)
    return "[image]"
  })
  if (json !== undefined) return typeof value === "string" ? value : json
  return ""
}

const console = {}
for (const level of ["log", "info", "warn", "error", "debug"]) {
  console[level] = (...values) => emit("console", values.map(v => {
    if (v instanceof Error) return v.stack || String(v)
    try { return format(v) } catch { return String(v) }
  }).join(" "))
}

function image(value) {
  if (Array.isArray(value)) {
    for (const block of value) image(block)
    return
  }
  if (value?.type === "image" && typeof value.reference === "string" && value.reference) {
    emit("imageReference", value.reference)
    return
  }
  const note = typeof value?.note === "string" ? value.note : ""
  if (value?.image_url !== undefined) value = value.image_url
  else if (value?.type === "image" && typeof value.data === "string" && value.data) {
    value = /^data:/i.test(value.data) ? value.data : "data:;base64," + value.data
  } else if (typeof value?.type === "string" && value.type !== "image") {
    throw new TypeError("image only accepts image blocks, got " + encode(value.type))
  }
  if (typeof value !== "string" || !value) throw new TypeError("image expects an image block or a base64 data URL")
  if (/^https?:/i.test(value)) throw new TypeError("remote image URLs are not supported. Pass a base64 data URL instead")
  emit("image", value, note)
}

function keyOf(key) {
  if (typeof key !== "string") throw new TypeError("store and load require a string key")
  return key
}

function store(key, value) {
  keyOf(key)
  const json = encode(value)
  if (json === undefined && value !== undefined) throw new TypeError("store expects a JSON value")
  put(key, json)
}

const normalize = s => s.toLowerCase().replace(/[^a-z0-9]/g, "")
const lookup = s => s.trim().replace(/[./]/g, "__").replace(/[^a-z0-9_$]/gi, "_").toLowerCase().replace(/^mcp__/, "")
const namespaces = new Map()
const entries = new Map()
const allTools = []
for (const t of catalog) {
  t.call = async (args = {}) => invoke(t.name, encode(args))
  if (!entries.has(t.js)) {
    entries.set(t.js, t)
    allTools.push(Object.freeze({
      name: t.js, group: t.group, namespace: t.namespace, direct: t.direct === true,
      get description() { return sample(t) },
      get inputSchema() { return t.schema && JSON.parse(encode(t.schema)) },
      get outputSchema() { return t.outputSchema && JSON.parse(encode(t.outputSchema)) },
    }))
  }
  if (!entries.has(t.name)) entries.set(t.name, t)
  if (!t.namespace) continue
  if (!namespaces.has(t.namespace)) namespaces.set(t.namespace, {name: t.namespace, aliases: new Set(), tools: []})
  const ns = namespaces.get(t.namespace)
  if (t.instructions) ns.instructions = t.instructions
  if (t.namespaceDescription) ns.description = t.namespaceDescription
  for (const alias of t.aliases ?? []) ns.aliases.add(alias)
  ns.tools.push(t)
}
// A real tool always takes precedence over a shorthand for another tool.
for (const t of catalog) {
  if (t.prefix && !t.js.startsWith(t.prefix) && !entries.has(t.prefix + t.js)) entries.set(t.prefix + t.js, t)
}

const views = new Map()
function toolView(prefix) {
  if (views.has(prefix)) return views.get(prefix)
  const view = prefix ? () => {} : Object.create(null)
  const names = []
  const groups = new Set()
  for (const [id, t] of entries) {
    if (!id.startsWith(prefix)) continue
    const name = id.slice(prefix.length)
    Object.defineProperty(view, name, {value: t.call, enumerable: true})
    if (id === t.name && id !== t.js) continue
    names.push(name)
    for (let i = name.indexOf("__"); i >= 0; i = name.indexOf("__", i + 2)) groups.add(name.slice(0, i))
  }
  const label = prefix ? "tools." + prefix.slice(0, -2) : "tools"
  const proxy = new Proxy(Object.freeze(view), {
    apply() {
      throw new TypeError(label + " is a namespace, not a tool. Call " + label + "." + names[0] + "(args).")
    },
    get(target, prop) {
      if (typeof prop !== "string" || prop in target || prop in Object.prototype || prop === "then" || prop === "toJSON") return target[prop]
      const key = normalize(prop)
      const matches = names.filter(name => normalize(name) === key)
      if (matches.length === 1) return target[matches[0]]
      const branches = [...groups].filter(group => normalize(group) === key)
      if (branches.length === 1) return toolView(prefix + branches[0] + "__")
      const near = names.filter(n => key && (normalize(n).includes(key) || key.includes(normalize(n))))
      const hint = near.length ? " Did you mean " + near.map(n => label + "." + n).join(", ") + "?" : ""
      throw new TypeError(label + "." + prop + " does not exist." + hint + " Try await api(" + encode(prefix + prop) + ").")
    }
  })
  views.set(prefix, proxy)
  return proxy
}

