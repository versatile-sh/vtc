function slug(s) {
  return s.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-')
}

function title(s) {
  return s.replace(/\b\w/g, (c) => c.toUpperCase())
}

function pad(s, n) {
  return s.length >= n ? s : s + ' '.repeat(n - s.length)
}

module.exports = { slug, title, pad }
