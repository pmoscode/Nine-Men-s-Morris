'use strict';

// Only follow ?next= to pages of this site. Returns an absolute URL so that the
// result cannot be reinterpreted as another host or a javascript: URL.
function safeNext(next) {
  try {
    const url = new URL(next, location.origin);
    if (next.startsWith('/') && url.origin === location.origin) return url.href;
  } catch { /* invalid URL */ }
  return '/lobby';
}

function registerForm() {
  const next = safeNext(new URLSearchParams(window.location.search).get('next') || '/lobby');
  return {
    name: '',
    error: '',
    loading: false,
    async submit() {
      this.error = '';
      this.loading = true;
      try {
        const res = await fetch('/api/player/register', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({name: this.name.trim()}),
        });
        const data = await res.json();
        if (!res.ok) { this.error = data.error || 'Error'; return; }
        window.location.href = next;
      } catch {
        this.error = 'Connection error';
      } finally {
        this.loading = false;
      }
    },
  };
}
