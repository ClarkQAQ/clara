const docs = document.querySelector('rapi-doc')

docs.addEventListener('before-render', ({detail: {spec}}) => {
  // RapiDoc uses operation-level security when building requests.
  for (const {post} of Object.values(spec.paths)) {
    if (post) post.security ??= spec.security
  }
})

docs.addEventListener('before-try', ({detail: {request, controller}}) => {
  const origin = new URL(request.url, window.location.href).origin
  const streaming = ['Content-Type', 'Accept'].some(header =>
    request.headers.get(header)?.includes('application/connect+'),
  )
  if (origin !== window.location.origin || streaming) {
    controller.abort()
    return
  }
  request.headers.set('Connect-Protocol-Version', '1')
})
