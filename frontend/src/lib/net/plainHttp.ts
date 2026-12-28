// isPrivateHost mirrors the server's privateHost: this machine or its own network. A name counts
// only as localhost, since others decide where it leads.
export function isPrivateHost(raw: string): boolean {
  const host = raw
    .trim()
    .toLowerCase()
    .replace(/^\[|\]$/g, '');
  if (host === 'localhost' || host.endsWith('.localhost')) return true;
  const v4 = host
    .replace(/^::ffff:(?=\d+\.)/, '')
    .match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return (
      a === 10 ||
      a === 127 ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && b === 168) ||
      (a === 169 && b === 254) ||
      (a === 100 && b >= 64 && b <= 127)
    );
  }
  return host.includes(':') && /^(::1$|f[cd]|fe[89ab])/.test(host);
}

// plainHttpUrl reports a panel address that carries its token unencrypted over a public network.
export function plainHttpUrl(url: string): boolean {
  if (!URL.canParse(url)) return false;
  const u = new URL(url);
  return u.protocol === 'http:' && !isPrivateHost(u.hostname);
}

// sameServer reports whether two panel addresses are one server: a stored token goes to no other.
export function sameServer(a: string, b: string): boolean {
  if (!URL.canParse(a) || !URL.canParse(b)) return a.trim() === b.trim();
  return new URL(a).origin === new URL(b).origin;
}
