export const keys = {
  server: {
    status: () => ['server', 'status'] as const,
    fail2banStatus: () => ['server', 'fail2banStatus'] as const,
    summary: () => ['server', 'summary'] as const,
  },
  nodes: {
    root: () => ['nodes'] as const,
    list: () => ['nodes', 'list'] as const,
  },
  ingress: {
    list: () => ['ingress', 'list'] as const,
  },
  backups: {
    targets: () => ['backups', 'targets'] as const,
  },
  certs: {
    list: () => ['certs', 'list'] as const,
  },
  addons: {
    list: () => ['addons', 'list'] as const,
  },
  webhooks: {
    list: () => ['webhooks', 'list'] as const,
    events: () => ['webhooks', 'events'] as const,
  },
  hosts: {
    root: () => ['hosts'] as const,
    list: () => ['hosts', 'list'] as const,
    raw: () => ['hosts', 'raw'] as const,
    byInbound: (inboundId: number) => ['hosts', 'byInbound', inboundId] as const,
    tags: () => ['hosts', 'tags'] as const,
  },
  wireguard: {
    importable: () => ['wireguard', 'importable'] as const,
  },
  access: {
    root: () => ['access'] as const,
    me: () => ['access', 'me'] as const,
    admins: () => ['access', 'admins'] as const,
    roles: () => ['access', 'roles'] as const,
    plans: () => ['access', 'plans'] as const,
    owners: () => ['access', 'owners'] as const,
    audit: (filter: Record<string, unknown>) => ['access', 'audit', filter] as const,
    auditSettings: () => ['access', 'auditSettings'] as const,
  },
  tunnels: {
    root: () => ['tunnels'] as const,
    list: () => ['tunnels', 'list'] as const,
    relays: () => ['tunnels', 'relays'] as const,
    relayEnds: (relayId: number) => ['tunnels', 'relays', relayId, 'ends'] as const,
    engines: () => ['tunnels', 'engines'] as const,
    upgrades: () => ['tunnels', 'upgrades'] as const,
    groups: () => ['tunnels', 'groups'] as const,
    groupsLive: (relayId: number) => ['tunnels', 'groups', 'live', relayId] as const,
    ports: (id: number) => ['tunnels', 'ports', id] as const,
    bench: () => ['tunnels', 'bench'] as const,
    benchHistory: () => ['tunnels', 'bench', 'history'] as const,
    benchCreated: (id: number) => ['tunnels', 'bench', 'created', id] as const,
    history: (span: string) => ['tunnels', 'history', span] as const,
  },
  subBalancers: {
    root: () => ['sub-balancers'] as const,
    list: () => ['sub-balancers', 'list'] as const,
  },
  appLocations: {
    list: () => ['app', 'locations'] as const,
  },
  appNotices: {
    list: () => ['app', 'notices'] as const,
  },
  subGuide: {
    view: () => ['sub-guide'] as const,
  },
  appStats: {
    list: (hours: number) => ['app', 'stats', hours] as const,
  },
  appReports: {
    root: () => ['app', 'reports'] as const,
    list: () => ['app', 'reports', 'list'] as const,
    unseen: () => ['app', 'reports', 'unseen'] as const,
    detail: (id: number) => ['app', 'reports', 'detail', id] as const,
  },
  settings: {
    root: () => ['settings'] as const,
    all: () => ['settings', 'all'] as const,
    defaults: () => ['settings', 'defaults'] as const,
    factoryDefaults: () => ['settings', 'factoryDefaults'] as const,
    subThemes: () => ['settings', 'subThemes'] as const,
    subThemeCatalog: () => ['settings', 'subThemeCatalog'] as const,
  },
  inbounds: {
    root: () => ['inbounds'] as const,
    slim: () => ['inbounds', 'slim'] as const,
    options: () => ['inbounds', 'options'] as const,
    amneziawgKernelReadiness: () => ['inbounds', 'amneziawgKernelReadiness'] as const,
    engines: () => ['inbounds', 'engines'] as const,
  },
  clients: {
    root: () => ['clients'] as const,
    list: (params: unknown) => ['clients', 'list', params] as const,
    all: () => ['clients', 'all'] as const,
    onlines: () => ['clients', 'onlines'] as const,
    onlinesByGuid: () => ['clients', 'onlinesByGuid'] as const,
    activeInbounds: () => ['clients', 'activeInbounds'] as const,
    lastOnline: () => ['clients', 'lastOnline'] as const,
    groups: () => ['clients', 'groups'] as const,
    usage: (email: string, params: unknown) => ['clients', 'usage', email, params] as const,
    limits: (email: string) => ['clients', 'limits', email] as const,
  },
  xray: {
    root: () => ['xray'] as const,
    config: () => ['xray', 'config'] as const,
    outboundsTraffic: () => ['xray', 'outboundsTraffic'] as const,
    geodata: {
      root: () => ['xray', 'geodata'] as const,
      files: () => ['xray', 'geodata', 'files'] as const,
      categories: (file: string, query: string) =>
        ['xray', 'geodata', 'categories', file, query] as const,
      entries: (file: string, code: string, query: string, offset: number, limit: number) =>
        ['xray', 'geodata', 'entries', file, code, query, offset, limit] as const,
    },
  },
} as const;
