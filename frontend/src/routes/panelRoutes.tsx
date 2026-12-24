import { lazy } from 'react';
import type { ComponentType } from 'react';
import {
  CloudUploadOutlined,
  ShareAltOutlined,
  ApiOutlined,
  AppstoreAddOutlined,
  NotificationOutlined,
  AuditOutlined,
  ClusterOutlined,
  CrownOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  ExportOutlined,
  GlobalOutlined,
  ImportOutlined,
  LineChartOutlined,
  ProfileOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  SwapOutlined,
  TagsOutlined,
  TeamOutlined,
  ToolOutlined,
} from '@ant-design/icons';

import { isTunnelEdition } from '@/utils/edition';
import type { Access } from '@/api/queries/useAccess';

// A relay's overview is its tunnels; the edition is fixed for the page's life.
const IndexPage = lazy(() =>
  isTunnelEdition() ? import('@/pages/relay/RelayOverviewPage') : import('@/pages/index/IndexPage'),
);
const InboundsPage = lazy(() => import('@/pages/inbounds/InboundsPage'));
const LiveTrafficPage = lazy(() => import('@/pages/live/LiveTrafficPage'));
const ClientsPage = lazy(() => import('@/pages/clients/ClientsPage'));
const GroupsPage = lazy(() => import('@/pages/groups/GroupsPage'));
const NodesPage = lazy(() => import('@/pages/nodes/NodesPage'));
const HostsPage = lazy(() => import('@/pages/hosts/HostsPage'));
const TunnelsPage = lazy(() => import('@/pages/tunnels/TunnelsPage'));
const IngressPage = lazy(() => import('@/pages/ingress/IngressPage'));
const BackupsPage = lazy(() => import('@/pages/backups/BackupsPage'));
const WebhooksPage = lazy(() => import('@/pages/webhooks/WebhooksPage'));
const CertificatesPage = lazy(() => import('@/pages/certs/CertificatesPage'));
const ImportPage = lazy(() => import('@/pages/import/ImportPage'));
const AddonsPage = lazy(() => import('@/pages/addons/AddonsPage'));
const SettingsPage = lazy(() => import('@/pages/settings/SettingsPage'));
const XrayPage = lazy(() => import('@/pages/xray/XrayPage'));
const ApiDocsPage = lazy(() => import('@/pages/api-docs/ApiDocsPage'));
const AdminsPage = lazy(() => import('@/pages/access/AdminsPage'));
const RolesPage = lazy(() => import('@/pages/access/RolesPage'));
const PlansPage = lazy(() => import('@/pages/access/PlansPage'));
const AuditPage = lazy(() => import('@/pages/access/AuditPage'));

// The sidebar groups pages under these headings, in this order.
export type RouteSection = 'home' | 'users' | 'network' | 'operations' | 'system';
export const ROUTE_SECTIONS: RouteSection[] = ['home', 'users', 'network', 'operations', 'system'];

export interface PanelRoute {
  path: string;
  titleKey: string;
  icon: ComponentType;
  component: ComponentType;
  section: RouteSection;
  // The permission the page needs; staff pages are never a reseller's.
  perm: string;
  staff?: boolean;
}

// The router, the sidebar, the page titles and the command palette all read this list, so a
// page cannot go missing from one of them.
export const PANEL_ROUTES: PanelRoute[] = [
  {
    path: '/',
    section: 'home',
    titleKey: 'menu.dashboard',
    icon: DashboardOutlined,
    component: IndexPage,
    perm: '',
  },
  {
    path: '/inbounds',
    section: 'network',
    titleKey: 'menu.inbounds',
    icon: ImportOutlined,
    component: InboundsPage,
    perm: 'pool:read',
  },
  {
    path: '/live',
    section: 'network',
    titleKey: 'menu.live',
    icon: LineChartOutlined,
    component: LiveTrafficPage,
    perm: 'pool:read',
  },
  {
    path: '/clients',
    section: 'users',
    titleKey: 'menu.clients',
    icon: TeamOutlined,
    component: ClientsPage,
    perm: 'users:read',
  },
  {
    path: '/groups',
    section: 'users',
    titleKey: 'menu.groups',
    icon: TagsOutlined,
    component: GroupsPage,
    perm: 'users:read',
    staff: true,
  },
  {
    path: '/nodes',
    section: 'network',
    titleKey: 'menu.nodes',
    icon: ClusterOutlined,
    component: NodesPage,
    perm: 'nodes:read',
  },
  {
    path: '/hosts',
    section: 'network',
    titleKey: 'menu.hosts',
    icon: GlobalOutlined,
    component: HostsPage,
    perm: 'pool:read',
  },
  {
    path: '/tunnels',
    section: 'network',
    titleKey: 'menu.tunnels',
    icon: DeploymentUnitOutlined,
    component: TunnelsPage,
    perm: 'tunnels:read',
  },
  {
    path: '/ingress',
    section: 'network',
    titleKey: 'menu.ingress',
    icon: ShareAltOutlined,
    component: IngressPage,
    perm: 'settings:read',
    staff: true,
  },
  {
    path: '/backups',
    section: 'operations',
    titleKey: 'menu.backups',
    icon: CloudUploadOutlined,
    component: BackupsPage,
    perm: 'backup:read',
    staff: true,
  },
  {
    path: '/import',
    section: 'users',
    titleKey: 'menu.import',
    icon: ImportOutlined,
    component: ImportPage,
    perm: 'users:write',
    staff: true,
  },
  {
    path: '/certs',
    section: 'network',
    titleKey: 'menu.certs',
    icon: SafetyCertificateOutlined,
    component: CertificatesPage,
    perm: 'settings:read',
    staff: true,
  },
  {
    path: '/webhooks',
    section: 'operations',
    titleKey: 'menu.webhooks',
    icon: NotificationOutlined,
    component: WebhooksPage,
    perm: 'users:read',
  },
  {
    path: '/outbound',
    section: 'network',
    titleKey: 'menu.outbounds',
    icon: ExportOutlined,
    component: XrayPage,
    perm: 'pool:read',
  },
  {
    path: '/routing',
    section: 'network',
    titleKey: 'menu.routing',
    icon: SwapOutlined,
    component: XrayPage,
    perm: 'pool:read',
  },
  {
    path: '/addons',
    section: 'system',
    titleKey: 'menu.addons',
    icon: AppstoreAddOutlined,
    component: AddonsPage,
    perm: 'settings:read',
    staff: true,
  },
  {
    path: '/settings',
    section: 'system',
    titleKey: 'menu.settings',
    icon: SettingOutlined,
    component: SettingsPage,
    perm: 'settings:read',
  },
  {
    path: '/xray',
    section: 'system',
    titleKey: 'menu.xray',
    icon: ToolOutlined,
    component: XrayPage,
    perm: 'pool:read',
  },
  {
    path: '/admins',
    section: 'system',
    titleKey: 'menu.admins',
    icon: CrownOutlined,
    component: AdminsPage,
    perm: 'admins:write',
  },
  {
    path: '/roles',
    section: 'system',
    titleKey: 'menu.roles',
    icon: SafetyCertificateOutlined,
    component: RolesPage,
    perm: 'admins:write',
  },
  {
    path: '/plans',
    section: 'users',
    titleKey: 'menu.plans',
    icon: ProfileOutlined,
    component: PlansPage,
    perm: 'plans:write',
  },
  {
    path: '/audit',
    section: 'operations',
    titleKey: 'menu.audit',
    icon: AuditOutlined,
    component: AuditPage,
    perm: 'audit:read',
  },
  {
    path: '/api-docs',
    section: 'system',
    titleKey: 'menu.apiDocs',
    icon: ApiOutlined,
    component: ApiDocsPage,
    perm: '',
  },
];

// A relay running the tunnel edition has no inbounds, clients or Xray to manage.
const TUNNEL_EDITION_PATHS = ['/', '/tunnels', '/settings', '/api-docs'];

// The pages the signed-in account may open: the edition's, then its permissions'.
export function navigableRoutes(access?: Access): PanelRoute[] {
  const edition = isTunnelEdition()
    ? PANEL_ROUTES.filter((route) => TUNNEL_EDITION_PATHS.includes(route.path))
    : PANEL_ROUTES;
  if (!access) return edition;
  return edition.filter((route) => access.can(route.perm) && !(route.staff && access.isReseller));
}

export const PANEL_ROUTE_PATHS = PANEL_ROUTES.map((route) => route.path);

export const PANEL_TITLE_KEYS: Record<string, string> = Object.fromEntries(
  PANEL_ROUTES.map((route) => [route.path, route.titleKey]),
);
