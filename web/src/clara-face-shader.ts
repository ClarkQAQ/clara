import { faceGeometry } from './clara-face-geometry'
import type { FaceFrame } from './clara-face-motion'

const vertexSource = `#version 300 es
void main() {
  vec2 p = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
  gl_Position = vec4(p * 2.0 - 1.0, 0.0, 1.0);
}`

function shaderColor(hex: string): string {
  const channels = [1, 3, 5].map(start => Number.parseInt(hex.slice(start, start + 2), 16))
  return `vec3(${channels.map(channel => `${channel}.`).join(', ')}) / 255.`
}

const fragmentSource = `#version 300 es
precision highp float;

uniform vec2 uSize;
uniform vec4 uBody;
uniform vec2 uScale;
uniform float uTaper;
uniform vec2 uGaze;
uniform vec4 uLeft;
uniform vec4 uRight;
uniform vec4 uLeftShape;
uniform vec4 uRightShape;
uniform vec2 uLeftMix;
uniform vec2 uRightMix;
uniform vec3 uSymbol;
out vec4 pixel;

const float faceSize = ${faceGeometry.size}.;
const vec2 faceCenter = vec2(${faceGeometry.center}.);
const vec2 faceRadii = vec2(${faceGeometry.radiusX}., ${faceGeometry.radiusY}.);
const vec2 heartRadii = vec2(${faceGeometry.heartHalfWidth}, ${faceGeometry.heartHalfHeight});
const float eyeFollow = float(${faceGeometry.eyeFollow});
const float eyeInset = float(${faceGeometry.eyeInset});
const vec3 faceColor = ${shaderColor(faceGeometry.fill)};
const vec3 featureColor = ${shaderColor(faceGeometry.featureFill)};

float ellipse(vec2 p, vec2 radii) {
  return (length(p / radii) - 1.) * min(radii.x, radii.y);
}

float capsule(vec2 p, float radius, float halfLength) {
  p.y -= clamp(p.y, -halfLength, halfLength);
  return length(p) - radius;
}

float strand(vec2 p, vec2 a, vec2 b, float top, float tip) {
  vec2 axis = b - a;
  float t = clamp(dot(p - a, axis) / max(dot(axis, axis), .0001), 0., 1.);
  return length(p - mix(a, b, t)) - mix(top, tip, t);
}

float smoothUnion(float a, float b, float width) {
  float h = max(width - abs(a - b), 0.) / width;
  return min(a, b) - h * h * width * .25;
}

float coverage(float d) {
  float edge = max(.55 * fwidth(d), .1);
  return 1. - smoothstep(-edge, edge, d);
}

float roundArc(vec2 p, float halfWidth, float sagitta, float thickness) {
  if (abs(sagitta) < .05) {
    return strand(p, vec2(-halfWidth, 0.), vec2(halfWidth, 0.), thickness, thickness);
  }
  // The chord ends at (+/-halfWidth, 0); the middle passes through (0, sagitta).
  float bend = abs(sagitta);
  float radius = (halfWidth * halfWidth + bend * bend) / (2. * bend);
  vec2 q = vec2(abs(p.x), p.y * sign(sagitta));
  vec2 radial = q - vec2(0., bend - radius);
  float d = radial.y * radius >= length(radial) * (radius - bend)
    ? abs(length(radial) - radius)
    : length(q - vec2(halfWidth, 0.));
  return d - thickness;
}

float heart(vec2 p) {
  p.x = abs(p.x);
  if (p.x + p.y > 1.) return length(p - vec2(.25, .75)) - .353553;
  return min(length(p - vec2(0., 1.)), length(p - .5 * max(p.x + p.y, 0.))) * sign(p.x - p.y);
}

float eye(vec2 p, vec4 bounds, vec4 shape, vec2 weights) {
  float angle = radians(shape.x);
  float c = cos(angle);
  float s = sin(angle);
  vec2 q = mat2(c, -s, s, c) * (p - bounds.xy);
  float radius = bounds.z;
  float halfLength = bounds.w;
  float d = capsule(q, radius, halfLength);
  if (weights.y > 0.) {
    vec2 radii = max(vec2(radius, radius + halfLength), vec2(.1));
    vec2 heartScale = radii / heartRadii;
    float heartEye = min(heartScale.x, heartScale.y) * heart(vec2(q.x, -q.y) / heartScale + vec2(0., heartRadii.y));
    d = mix(d, heartEye, weights.y);
  }
  if (weights.x > 0.) {
    float halfWidth = shape.y;
    float arc = roundArc(q, halfWidth, clamp(shape.z, -halfWidth, halfWidth), shape.w);
    d = mix(d, arc, weights.x);
  }
  return d;
}

float symbol(vec2 p, float t, float alert, float phase) {
  float bounce = (1. - alert) * smoothstep(.70, 1., t) * 2.7;
  float clock = phase * .012;
  vec2 left = mix(faceCenter, mix(vec2(40., 64. + bounce * sin(clock)), vec2(64., 89.), alert), t);
  vec2 mid = mix(faceCenter, mix(vec2(64., 64. + bounce * sin(clock - 1.05)), vec2(64., 55.), alert), t);
  vec2 right = mix(faceCenter, mix(vec2(88., 64. + bounce * sin(clock - 2.1)), vec2(64., 58.), alert), t);
  float point = length(p - left) - mix(8.6, 7.8, alert) * t;
  float bar = strand(p, mid - vec2(0., 14. * alert * t), mid + vec2(0., 14. * alert * t),
                     mix(8.6, 10., alert) * t, mix(8.6, 5.5, alert) * t);
  float third = length(p - right) - 8.6 * t + 22. * alert;
  float bridge = .08 + 15. * sin(3.14159265 * t);
  return smoothUnion(smoothUnion(point, bar, bridge), third, bridge);
}

void main() {
  vec2 uv = vec2(gl_FragCoord.x, uSize.y - gl_FragCoord.y);
  vec2 p = (uv - .5 * uSize) * faceSize / min(uSize.x, uSize.y) + faceCenter;
  float t = uSymbol.x;
  float headScale = mix(1., .14, smoothstep(0., .94, t));
  vec2 q = mat2(uBody.z, -uBody.w, uBody.w, uBody.z) * (p - faceCenter - uBody.xy) / headScale;

  // The lower half widens and settles when positive taper squashes the head.
  float y = clamp(q.y / (faceRadii.y * uScale.y), -1.15, 1.15);
  float widthScale = max(uScale.x * (1. + uTaper * y), .55);
  float heightScale = uScale.y * (1. - .14 * max(uTaper, 0.) * max(y, 0.));
  float head = ellipse(q / vec2(widthScale, heightScale), faceRadii) * min(widthScale, heightScale) * headScale;
  vec2 eyeScale = mix(vec2(1.), uScale, eyeFollow);
  vec2 gaze = q / eyeScale + faceCenter - uGaze;
  float eyes = min(eye(gaze, uLeft, uLeftShape, uLeftMix), eye(gaze, uRight, uRightShape, uRightMix));
  eyes *= min(eyeScale.x, eyeScale.y) * headScale;
  float ink = coverage(max(eyes, head + eyeInset)) * (1. - smoothstep(.08, .55, t));

  float d = head + 14. * smoothstep(.70, 1., t);
  if (t > 0.) {
    float marks = symbol(p, t, uSymbol.y, uSymbol.z);
    d = smoothUnion(d, marks, .08 + 13. * sin(3.14159265 * t));
  }
  pixel = vec4(mix(faceColor, featureColor, ink), coverage(d));
}`

export type FaceRenderer = {
  paint: (frame: FaceFrame, dimensions?: {width: number; height: number}) => boolean
  dispose: () => void
}

function compile(gl: WebGL2RenderingContext, kind: number, source: string) {
  const shader = gl.createShader(kind)
  if (!shader) return
  gl.shaderSource(shader, source)
  gl.compileShader(shader)
  if (gl.getShaderParameter(shader, gl.COMPILE_STATUS)) return shader
  gl.deleteShader(shader)
}

function createProgram(gl: WebGL2RenderingContext) {
  const vertex = compile(gl, gl.VERTEX_SHADER, vertexSource)
  const fragment = compile(gl, gl.FRAGMENT_SHADER, fragmentSource)
  const program = vertex && fragment ? gl.createProgram() : null
  if (program && vertex && fragment) {
    gl.attachShader(program, vertex)
    gl.attachShader(program, fragment)
    gl.linkProgram(program)
  }
  if (vertex) gl.deleteShader(vertex)
  if (fragment) gl.deleteShader(fragment)
  if (!program) return
  if (gl.getProgramParameter(program, gl.LINK_STATUS)) return program
  gl.deleteProgram(program)
}

export function createFaceRenderer(canvas: HTMLCanvasElement): FaceRenderer | undefined {
  const gl = canvas.getContext('webgl2', {alpha: true, premultipliedAlpha: false, antialias: false, depth: false, stencil: false})
  if (!gl || gl.isContextLost()) return
  const program = createProgram(gl)
  if (!program) return
  const size = gl.getUniformLocation(program, 'uSize')
  const body = gl.getUniformLocation(program, 'uBody')
  const scale = gl.getUniformLocation(program, 'uScale')
  const taper = gl.getUniformLocation(program, 'uTaper')
  const gaze = gl.getUniformLocation(program, 'uGaze')
  const symbol = gl.getUniformLocation(program, 'uSymbol')
  const left = gl.getUniformLocation(program, 'uLeft')
  const right = gl.getUniformLocation(program, 'uRight')
  const leftShape = gl.getUniformLocation(program, 'uLeftShape')
  const rightShape = gl.getUniformLocation(program, 'uRightShape')
  const leftMix = gl.getUniformLocation(program, 'uLeftMix')
  const rightMix = gl.getUniformLocation(program, 'uRightMix')
  gl.useProgram(program)

  const setEye = (bounds: WebGLUniformLocation | null, shape: WebGLUniformLocation | null, weights: WebGLUniformLocation | null, value: FaceFrame['left']) => {
    gl.uniform4f(bounds, value.x, value.y, value.radius, value.length)
    gl.uniform4f(shape, value.angle, value.arcWidth, value.arcBend, value.arcRadius)
    gl.uniform2f(weights, value.arc, value.heart)
  }

  return {
    paint(frame, dimensions) {
      if (gl.isContextLost()) return false
      const ratio = Math.min(canvas.ownerDocument.defaultView?.devicePixelRatio ?? 1, 2)
      const width = dimensions?.width ?? Math.round(canvas.clientWidth * ratio)
      const height = dimensions?.height ?? Math.round(canvas.clientHeight * ratio)
      if (!width || !height) return false
      if (canvas.width !== width) canvas.width = width
      if (canvas.height !== height) canvas.height = height
      gl.viewport(0, 0, gl.drawingBufferWidth, gl.drawingBufferHeight)
      gl.uniform2f(size, gl.drawingBufferWidth, gl.drawingBufferHeight)
      const angle = frame.roll * Math.PI / 180
      gl.uniform4f(body, frame.x, frame.y, Math.cos(angle), Math.sin(angle))
      gl.uniform2f(scale, frame.scaleX, frame.scaleY)
      gl.uniform1f(taper, frame.taper)
      gl.uniform2f(gaze, frame.lookX, frame.lookY)
      gl.uniform3f(symbol, frame.symbol.blend, frame.symbol.alert, frame.symbol.phase)
      setEye(left, leftShape, leftMix, frame.left)
      setEye(right, rightShape, rightMix, frame.right)
      gl.drawArrays(gl.TRIANGLES, 0, 3)
      return true
    },
    dispose() {
      gl.useProgram(null)
      gl.deleteProgram(program)
    },
  }
}
