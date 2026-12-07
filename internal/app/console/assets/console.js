/* MyCloud Console — dependency-free, same-origin vanilla JavaScript client. */
(() => {
  'use strict';

  const app = document.getElementById('app');
  const modal = document.getElementById('modal');
  const modalContent = document.getElementById('modal-content');
  const toastRegion = document.getElementById('toast-region');
  const ACCESS_KEY = 'mycloud.console.access_token';
  const EXPIRY_KEY = 'mycloud.console.access_expires_at';
  const TX_KEY = 'mycloud.console.oidc_transaction';
  const INVITE_KEY = 'mycloud.invitation.pending_token';

  const state = {
    config: null, discovery: null, user: null, organizations: [], organization: null,
    projects: [], project: null, page: 'overview', members: [], invitations: [], projectMembers: [], auditEvents: [], auditFilters: {},
    hosts: [], resources: [], quotas: [], usage: null, loading: false,
    menuOpen: false, mobileOpen: false, onboarding: false,
  };

  const icons = {
    overview: '<path d="M3 3h8v8H3zM13 3h8v5h-8zM13 10h8v11h-8zM3 13h8v8H3z"/>',
    projects: '<path d="M3 7.5 12 3l9 4.5v9L12 21l-9-4.5z"/><path d="M12 21v-9.5M3.5 7.8 12 12l8.5-4.2"/>',
    resources: '<rect x="3" y="3" width="18" height="7" rx="1.5"/><rect x="3" y="14" width="18" height="7" rx="1.5"/><path d="M7 6.5h.01M7 17.5h.01"/>',
    team: '<circle cx="9" cy="8" r="3"/><path d="M3 20v-1a6 6 0 0 1 12 0v1M16 5.5a3 3 0 0 1 0 5.8M18 14a5 5 0 0 1 3 4.6V20"/>',
    compute: '<rect x="3" y="3" width="18" height="7" rx="1.5"/><rect x="3" y="14" width="18" height="7" rx="1.5"/><path d="M7 6.5h.01M7 17.5h.01M17 6.5h1M17 17.5h1"/>',
    quotas: '<path d="M4 19V5M4 19h17M8 15v-4M13 15V7M18 15V3"/>',
    audit: '<path d="M4 19V5M4 19h17M7 15l3-4 3 2 5-7"/><circle cx="18" cy="6" r="1.5"/>',
    settings: '<circle cx="12" cy="12" r="3"/><path d="m19.4 15 .1.1 1.4 1.1-1.4 2.4-1.8-.6a8 8 0 0 1-1.5.9l-.3 1.9h-2.8l-.3-1.9a8 8 0 0 1-1.5-.9l-1.8.6-1.4-2.4L7.5 15a8 8 0 0 1 0-1.8l-1.4-1.1 1.4-2.4 1.8.6a8 8 0 0 1 1.5-.9l.3-1.9h2.8l.3 1.9a8 8 0 0 1 1.5.9l1.8-.6 1.4 2.4-1.4 1.1a8 8 0 0 1-.1 1.8Z"/>',
  };

  const esc = (value) => String(value ?? '').replace(/[&<>"']/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
  const initials = (value) => (String(value || 'U').trim().split(/[\s@._-]+/).filter(Boolean).slice(0, 2).map((part) => part[0].toUpperCase()).join('') || 'U');
  const fmtDate = (value) => value ? new Date(value).toLocaleString() : '—';
  const fmtNumber = (value) => Number(value || 0).toLocaleString();
  const human = (value) => String(value || 'unknown').replaceAll('_', ' ');
  const slugify = (value) => String(value || '').toLowerCase().trim().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 63);
  const token = () => Array.from(crypto.getRandomValues(new Uint8Array(18)), (b) => b.toString(16).padStart(2, '0')).join('');
  const svg = (name) => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${icons[name] || ''}</svg>`;
  const accessToken = () => {
    const expiry = Number(sessionStorage.getItem(EXPIRY_KEY) || 0);
    if (!sessionStorage.getItem(ACCESS_KEY) || Date.now() > expiry - 30000) return '';
    return sessionStorage.getItem(ACCESS_KEY) || '';
  };

  function toast(message, type = 'success') {
    const node = document.createElement('div');
    node.className = `toast ${type === 'error' ? 'error' : type === 'success' ? 'success' : ''}`;
    node.textContent = message;
    toastRegion.append(node);
    window.setTimeout(() => node.remove(), 5000);
  }

  function errorMessage(error) {
    return error?.message || 'The request could not be completed.';
  }

  async function api(path, options = {}) {
    const headers = new Headers(options.headers || {});
    headers.set('Accept', 'application/json');
    if (options.body !== undefined) headers.set('Content-Type', 'application/json');
    const bearer = accessToken();
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`);
    let response;
    try {
      response = await fetch(`${state.config.api_base}${path}`, { ...options, headers, cache: 'no-store' });
    } catch (err) {
      throw new Error('Cannot reach the MyCloud API. Check that the local services are running.');
    }
    const contentType = response.headers.get('content-type') || '';
    const payload = contentType.includes('json') ? await response.json().catch(() => ({})) : await response.text();
    if (!response.ok) {
      if (response.status === 401) {
        clearSession();
        renderLogin('Your session expired. Please sign in again.');
      }
      const message = payload?.error?.message || payload?.message || `Request failed (${response.status})`;
      throw new Error(message);
    }
    return payload;
  }

  function clearSession() {
    sessionStorage.removeItem(ACCESS_KEY);
    sessionStorage.removeItem(EXPIRY_KEY);
  }

  function base64url(bytes) {
    let binary = '';
    bytes.forEach((byte) => { binary += String.fromCharCode(byte); });
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }

  function decodeJWTPart(part) {
    const normalized = part.replace(/-/g, '+').replace(/_/g, '/');
    return JSON.parse(atob(normalized.padEnd(Math.ceil(normalized.length / 4) * 4, '=')));
  }

  async function oidcMetadata() {
    if (!state.discovery) {
      const response = await fetch(`${state.config.issuer}/.well-known/openid-configuration`, { cache: 'no-store' });
      if (!response.ok) throw new Error('Cannot load Keycloak OIDC metadata. Confirm the mycloud realm is running.');
      state.discovery = await response.json();
    }
    return state.discovery;
  }

  async function validateIDToken(idToken, expectedNonce, metadata) {
    const parts = String(idToken || '').split('.');
    if (parts.length !== 3) throw new Error('Identity provider returned an invalid ID token.');
    const header = decodeJWTPart(parts[0]);
    const claims = decodeJWTPart(parts[1]);
    if (header.alg !== 'RS256' || !header.kid) throw new Error('Unsupported ID token signing algorithm.');
    if (claims.iss !== state.config.issuer || !String(claims.nonce || '').length || claims.nonce !== expectedNonce) throw new Error('ID token issuer or nonce validation failed.');
    const aud = Array.isArray(claims.aud) ? claims.aud : [claims.aud];
    if (!aud.includes(state.config.client_id) || (aud.length > 1 && claims.azp !== state.config.client_id)) throw new Error('ID token audience validation failed.');
    if (Number(claims.exp || 0) * 1000 <= Date.now()) throw new Error('Identity token has expired.');
    const jwksResponse = await fetch(metadata.jwks_uri, { cache: 'no-store' });
    if (!jwksResponse.ok) throw new Error('Cannot retrieve Keycloak signing keys.');
    const jwks = await jwksResponse.json();
    const jwk = (jwks.keys || []).find((key) => key.kid === header.kid && key.kty === 'RSA' && (!key.use || key.use === 'sig'));
    if (!jwk) throw new Error('The identity token signing key was not found.');
    const publicKey = await crypto.subtle.importKey('jwk', jwk, { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }, false, ['verify']);
    const signature = Uint8Array.from(atob(parts[2].replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(parts[2].length / 4) * 4, '=')), (c) => c.charCodeAt(0));
    const signed = new TextEncoder().encode(`${parts[0]}.${parts[1]}`);
    if (!await crypto.subtle.verify('RSASSA-PKCS1-v1_5', publicKey, signature, signed)) throw new Error('Identity token signature validation failed.');
    return claims;
  }

  async function beginLogin(mode = 'login') {
    try {
      const metadata = await oidcMetadata();
      const random = (size) => crypto.getRandomValues(new Uint8Array(size));
      const verifier = base64url(random(48));
      const challenge = base64url(new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier))));
      const stateValue = base64url(random(24));
      const nonceValue = base64url(random(24));
      const redirectURI = `${window.location.origin}/auth/callback`;
      sessionStorage.setItem(TX_KEY, JSON.stringify({ state: stateValue, nonce: nonceValue, verifier, redirect_uri: redirectURI }));
      const url = new URL(metadata.authorization_endpoint);
      url.search = new URLSearchParams({
        client_id: state.config.client_id, response_type: 'code', scope: 'openid profile email',
        redirect_uri: redirectURI, state: stateValue, nonce: nonceValue,
        code_challenge: challenge, code_challenge_method: 'S256',
        ...(mode === 'register' ? { prompt: 'create' } : { prompt: 'login' }),
      }).toString();
      window.location.assign(url.toString());
    } catch (error) {
      toast(errorMessage(error), 'error');
    }
  }

  async function handleCallback() {
    if (window.location.pathname !== '/auth/callback') return false;
    const params = new URLSearchParams(window.location.search);
    const code = params.get('code');
    const stateValue = params.get('state');
    const authError = params.get('error_description') || params.get('error');
    history.replaceState({}, document.title, '/auth/callback');
    if (authError) throw new Error(authError);
    const tx = JSON.parse(sessionStorage.getItem(TX_KEY) || 'null');
    if (!tx || !code || !stateValue || stateValue !== tx.state) throw new Error('Sign-in state validation failed. Please try again.');
    sessionStorage.removeItem(TX_KEY);
    const metadata = await oidcMetadata();
    const response = await fetch(metadata.token_endpoint, {
      method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({ grant_type: 'authorization_code', client_id: state.config.client_id, redirect_uri: tx.redirect_uri, code, code_verifier: tx.verifier }),
    });
    const payload = await response.json().catch(() => ({}));
    if (!response.ok || !payload.access_token || !payload.id_token) throw new Error(payload.error_description || 'Keycloak could not complete sign-in.');
    await validateIDToken(payload.id_token, tx.nonce, metadata);
    sessionStorage.setItem(ACCESS_KEY, payload.access_token);
    sessionStorage.setItem(EXPIRY_KEY, String(Date.now() + Math.max(60, Number(payload.expires_in || 300)) * 1000));
    return true;
  }

  function captureInvitationToken() {
    if (window.location.pathname !== '/invitations/accept' || !window.location.hash) return;
    const params = new URLSearchParams(window.location.hash.slice(1));
    const pending = params.get('token');
    if (pending) sessionStorage.setItem(INVITE_KEY, pending);
    history.replaceState({}, document.title, '/invitations/accept');
  }

  async function acceptPendingInvitation() {
    const pending = sessionStorage.getItem(INVITE_KEY);
    if (!pending || !accessToken()) return;
    try {
      const result = await api('/invitations/accept', { method: 'POST', body: JSON.stringify({ token: pending }) });
      sessionStorage.removeItem(INVITE_KEY);
      toast(`Invitation accepted. You joined ${result.organization_name || 'the organization'} as ${result.role_key || 'a member'}.`);
      await loadIdentity();
    } catch (error) {
      // Keep the token during transient API/network failure. Invalid/expired tokens
      // are also safe to retain only in this browser tab; users can retry or clear it.
      toast(errorMessage(error), 'error');
    }
  }

  async function loadIdentity() {
    state.user = await api('/me');
    const orgPage = await api('/organizations?page_size=100');
    state.organizations = orgPage.items || [];
    const savedID = sessionStorage.getItem('mycloud.console.organization_id');
    state.organization = state.organizations.find((item) => item.id === savedID) || state.organizations[0] || null;
    if (state.organization) sessionStorage.setItem('mycloud.console.organization_id', state.organization.id);
  }

  async function loadProjects() {
    if (!state.organization) { state.projects = []; state.project = null; return; }
    const page = await api(`/organizations/${encodeURIComponent(state.organization.id)}/projects?page_size=100`);
    state.projects = page.items || [];
    const saved = sessionStorage.getItem('mycloud.console.project_id');
    state.project = state.projects.find((project) => project.id === saved) || state.projects[0] || null;
    if (state.project) sessionStorage.setItem('mycloud.console.project_id', state.project.id);
  }

  function showModal(title, body) {
    modalContent.innerHTML = `<div class="modal-head"><h2 class="modal-title">${esc(title)}</h2><button class="modal-x" type="button" data-action="close-modal" aria-label="Close">×</button></div><div class="modal-body">${body}</div>`;
    if (typeof modal.showModal === 'function') modal.showModal();
    else modal.setAttribute('open', '');
  }

  function closeModal() { if (typeof modal.close === 'function') modal.close(); else modal.removeAttribute('open'); }

  function renderLogin(message = '') {
    const invitation = sessionStorage.getItem(INVITE_KEY) ? '<div class="notice success">An organization invitation is ready. Sign in or create the account using the invited email address, verify that email, and MyCloud will complete the invitation.</div>' : '';
    app.innerHTML = `
      <section class="login-screen">
        <div class="login-copy">
          <div class="login-brand"><div class="brand-mark">M</div><div><div class="brand-word">MyCloud</div><div class="brand-caption">CLOUD CONTROL PLANE</div></div></div>
          <div class="eyebrow" style="color:#8eaddb">YOUR INFRASTRUCTURE, ONE CONTROL PLANE</div>
          <h1>Build, operate and scale your cloud.</h1>
          <p>A unified workspace for organizations, projects, identity, compute hosts, resources and usage. Sign in to manage your MyCloud environment.</p>
          <div class="feature-pills"><span class="feature-pill">Organization IAM</span><span class="feature-pill">KVM / libvirt compute</span><span class="feature-pill">Resource lifecycle</span><span class="feature-pill">Quota management</span></div>
        </div>
        <div class="login-card">
          <h2>Welcome to MyCloud</h2><p>Use your MyCloud identity to open the control panel. New users can create an account with email verification.</p>
          ${message ? `<div class="error-box">${esc(message)}</div>` : ''}${invitation}
          <div class="login-buttons"><button class="btn btn-primary" data-action="login">Sign in</button><button class="btn btn-secondary" data-action="register">Create account</button></div>
          <p class="login-note">Identity and passwords are managed by Keycloak. MyCloud never receives or stores your password. Self-registration is enabled; verify your email before accepting an IAM invitation. For local development, registration emails are available in Mailpit at <span class="mono">127.0.0.1:8025</span>.</p>
        </div>
      </section>`;
  }

  function renderOnboarding() {
    app.innerHTML = `<div class="onboarding"><div class="onboarding-card panel">
      <div class="brand-row" style="padding:0 0 22px"><div class="brand-mark">M</div><div><div class="brand-word" style="color:#172033">MyCloud</div><div class="brand-caption" style="color:#8190a5">CLOUD CONTROL PLANE</div></div></div>
      <div class="eyebrow">ACCOUNT SETUP</div><h1>Create your MyCloud account</h1>
      <p>This first organization is your cloud account boundary. You become its protected Account root user, with full control to invite IAM users and grant organization or project permissions.</p>
      <div class="onboarding-steps"><div class="step-card"><div class="step-num">01</div><div class="step-title">Create cloud account</div><div class="step-desc">You become the protected Account root user.</div></div><div class="step-card"><div class="step-num">02</div><div class="step-title">Create a project</div><div class="step-desc">Separate workloads and resource access.</div></div><div class="step-card"><div class="step-num">03</div><div class="step-title">Invite IAM users</div><div class="step-desc">Grant each user only the roles and project access they need.</div></div></div>
      <form data-form="create-organization"><div class="form-grid"><label class="field"><span>Organization name</span><input name="name" required maxlength="100" placeholder="Acme Cloud" autocomplete="organization"></label><label class="field"><span>Organization slug</span><input name="slug" required maxlength="63" pattern="[a-z0-9]+(-[a-z0-9]+)*" placeholder="acme-cloud"></label></div><div class="form-actions"><button class="btn btn-primary" type="submit">Create account</button></div></form>
      <p class="login-note">Signed in as ${esc(state.user?.email || state.user?.display_name || 'MyCloud user')} · <button class="btn btn-ghost btn-small" type="button" data-action="logout">Sign out</button></p>
    </div></div>`;
  }

  function navItem(page, label, icon) { return `<button class="nav-link ${state.page === page ? 'active' : ''}" data-action="navigate" data-page="${page}">${svg(icon)}<span>${label}</span></button>`; }

  function renderShell(content) {
    const orgOptions = state.organizations.map((org) => `<option value="${esc(org.id)}" ${org.id === state.organization?.id ? 'selected' : ''}>${esc(org.name)}</option>`).join('');
    const display = state.user?.display_name || state.user?.email || 'MyCloud user';
    app.innerHTML = `<div class="app-shell">
      <aside class="sidebar ${state.mobileOpen ? 'open' : ''}" id="sidebar">
        <div class="brand-row"><div class="brand-mark">M</div><div><div class="brand-word">MyCloud</div><div class="brand-caption">CLOUD CONTROL PLANE</div></div></div>
        <div class="workspace-label">Workspace</div><div class="nav-group">${navItem('overview','Overview','overview')}${navItem('projects','Projects','projects')}${navItem('resources','Resources','resources')}</div>
        <div class="workspace-label">Access & infrastructure</div><div class="nav-group">${navItem('team','Team & IAM','team')}${navItem('audit','Audit history','audit')}${navItem('compute','Compute hosts','compute')}${navItem('quotas','Quotas & usage','quotas')}</div>
        <div class="nav-spacer"></div><div class="sidebar-bottom"><span class="online-dot"></span>MyCloud API console<br><span>Local control plane · ${esc(state.config.app_name)}</span></div>
      </aside><div class="mobile-overlay ${state.mobileOpen ? 'show' : ''}" data-action="mobile-close"></div>
      <section class="main-shell"><header class="topbar"><div class="top-left"><button class="icon-button mobile-menu" data-action="mobile-toggle">☰</button><span class="breadcrumb">MyCloud <span style="color:#c2cad5">/</span> ${esc(pageLabel())}</span></div><div class="top-right">
        <select class="top-select" id="org-select" aria-label="Select organization">${orgOptions}</select><button class="btn btn-secondary btn-small" data-action="create-organization" title="Create another organization">＋ Organization</button><span class="environment-pill">Development</span>
        <div class="user-menu ${state.menuOpen ? 'open' : ''}"><button class="icon-button user-chip" data-action="user-menu"><span class="avatar">${esc(initials(display))}</span><span><span class="user-name">${esc(display)}</span><span class="user-sub">${esc(state.user?.email || 'Signed in')}</span></span></button><div class="user-menu-pop"><button data-action="account">Account details</button><button data-action="logout">Sign out</button></div></div>
      </div></header><main class="content">${content}<div class="footer-note">MyCloud Control Plane · API-backed console · Local development</div></main></section></div>`;
  }

  function pageLabel() { return ({ overview: 'Overview', projects: 'Projects', resources: 'Resources', team: 'Team & IAM', audit: 'Audit history', compute: 'Compute hosts', quotas: 'Quotas & usage', account: 'Account' })[state.page] || 'Overview'; }
  function pageHead(title, subtitle, action = '') { return `<div class="page-head"><div><div class="eyebrow">${esc(state.organization?.name || 'MyCloud workspace')}</div><h1 class="page-title">${title}</h1><p class="page-subtitle">${subtitle}</p></div><div class="button-row">${action}</div></div>`; }
  function panel(title, body, note = '') { return `<section class="panel"><div class="panel-head"><div><h3 class="panel-title">${title}</h3>${note ? `<div class="panel-note">${note}</div>` : ''}</div></div><div class="panel-body">${body}</div></section>`; }
  function statusBadge(value) { const normalized = String(value || 'unknown').toLowerCase().replace(/[^a-z0-9_-]/g, ''); return `<span class="status status-${esc(normalized)}">${esc(human(value))}</span>`; }
  function empty(text, action = '') { return `<div class="inline-empty">${esc(text)}${action ? `<div style="margin-top:12px">${action}</div>` : ''}</div>`; }
  function orgBase() { return `/organizations/${encodeURIComponent(state.organization.id)}`; }
  function projectBase() { if (!state.project) throw new Error('Create or select a project first.'); return `${orgBase()}/projects/${encodeURIComponent(state.project.id)}`; }

  async function renderPage() {
    if (!accessToken()) return renderLogin();
    if (!state.user) {
      app.innerHTML = '<div class="boot-screen"><div class="brand-mark">M</div><div class="boot-title">Loading MyCloud</div><div class="spinner"></div><p>Loading your identity and workspace…</p></div>';
      try { await loadIdentity(); } catch (error) { renderLogin(errorMessage(error)); return; }
    }
    if (!state.organization) return renderOnboarding();
    let content;
    try {
      await loadProjects();
      switch (state.page) {
        case 'projects': content = await pageProjects(); break;
        case 'resources': content = await pageResources(); break;
        case 'team': content = await pageTeam(); break;
        case 'audit': content = await pageAudit(); break;
        case 'compute': content = await pageCompute(); break;
        case 'quotas': content = await pageQuotas(); break;
        case 'account': content = pageAccount(); break;
        default: state.page = 'overview'; content = await pageOverview();
      }
      renderShell(content);
    } catch (error) {
      if (!accessToken()) return renderLogin(errorMessage(error));
      renderShell(`${pageHead(pageLabel(), 'The page could not load its data.') }<div class="notice error">${esc(errorMessage(error))}</div><button class="btn btn-secondary" data-action="refresh">Try again</button>`);
    }
  }

  async function pageOverview() {
    const org = orgBase();
    const tasks = await Promise.allSettled([
      api(`${org}/compute/hosts`), api(`${org}/members?page_size=100`),
      state.project ? api(`${projectBase()}/resources`) : Promise.resolve({ items: [] }),
      api(`${org}/quotas`),
    ]);
    state.hosts = tasks[0].status === 'fulfilled' ? tasks[0].value.items || [] : [];
    state.members = tasks[1].status === 'fulfilled' ? tasks[1].value.items || [] : [];
    state.resources = tasks[2].status === 'fulfilled' ? tasks[2].value.items || [] : [];
    state.quotas = tasks[3].status === 'fulfilled' ? tasks[3].value.items || [] : [];
    const stats = [
      ['Projects', state.projects.length, 'projects in this organization', 'projects'],
      ['Team members', state.members.length, 'active and invited identities', 'team'],
      ['Compute hosts', state.hosts.length, `${state.hosts.filter((h) => h.status === 'online').length} online`, 'compute'],
      ['Resources', state.resources.length, 'in selected project', 'resources'],
    ];
    const statHTML = stats.map(([label, value, foot, icon]) => `<div class="stat-card"><div class="stat-top"><span>${label}</span><span class="stat-icon">${svg(icon)}</span></div><div class="stat-value">${fmtNumber(value)}</div><div class="stat-foot">${esc(foot)}</div></div>`).join('');
    const resourceRows = state.resources.slice(0, 6).map((r) => `<tr><td><span class="strong">${esc(r.name)}</span><div class="muted mono">${esc(r.resource_type)}</div></td><td>${esc(r.provider)}</td><td>${esc(r.region)}</td><td>${statusBadge(r.status)}</td></tr>`).join('') || `<tr><td colspan="4" class="empty-row">No resources in this project yet.</td></tr>`;
    const hostRows = state.hosts.slice(0, 5).map((h) => `<tr><td class="strong">${esc(h.name)}</td><td>${esc(h.region)}</td><td>${statusBadge(h.status)}</td></tr>`).join('') || `<tr><td colspan="3" class="empty-row">No compute hosts registered.</td></tr>`;
    const quick = `<div class="quick-list"><button class="quick-item" data-action="navigate" data-page="projects"><span class="quick-icon">${svg('projects')}</span><span class="quick-copy"><span class="quick-title">Create a project</span><span class="quick-desc">Organize services and workloads</span></span><span class="quick-arrow">›</span></button><button class="quick-item" data-action="navigate" data-page="team"><span class="quick-icon">${svg('team')}</span><span class="quick-copy"><span class="quick-title">Invite a team member</span><span class="quick-desc">Grant organization-level IAM access</span></span><span class="quick-arrow">›</span></button><button class="quick-item" data-action="navigate" data-page="compute"><span class="quick-icon">${svg('compute')}</span><span class="quick-copy"><span class="quick-title">Register a compute host</span><span class="quick-desc">Connect a KVM/libvirt host</span></span><span class="quick-arrow">›</span></button><button class="quick-item" data-action="navigate" data-page="resources"><span class="quick-icon">${svg('resources')}</span><span class="quick-copy"><span class="quick-title">Launch a compute instance</span><span class="quick-desc">Provision a VM in the selected project</span></span><span class="quick-arrow">›</span></button></div>`;
    return `${pageHead('Cloud overview', 'A live view of your organization, compute fleet and workloads.', `<button class="btn btn-primary" data-action="create-resource">＋ Launch instance</button>`)}
      <div class="health-banner">${svg('overview')}<span><strong>Control plane connected.</strong> Dashboard data is loaded from the MyCloud API for the selected organization.</span></div>
      <div class="grid stats-grid">${statHTML}</div>
      <div class="grid dashboard-grid">${panel('Recent resources', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Name / type</th><th>Provider</th><th>Region</th><th>Status</th></tr></thead><tbody>${resourceRows}</tbody></table></div>`, state.project ? `Project: ${esc(state.project.name)}` : 'Create a project to begin')}${panel('Quick actions', quick, 'Common cloud operations')}</div>
      <div style="height:16px"></div>${panel('Compute fleet', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Host</th><th>Region</th><th>Status</th></tr></thead><tbody>${hostRows}</tbody></table></div>`, `${state.hosts.filter((h) => h.status === 'online').length} online · ${state.hosts.length} total`)}`;
  }

  async function pageProjects() {
    const rows = state.projects.map((project) => `<tr><td><span class="strong">${esc(project.name)}</span><div class="muted mono">${esc(project.id)}</div></td><td class="mono">${esc(project.slug)}</td><td>${statusBadge(project.status)}</td><td>${fmtDate(project.created_at)}</td><td><button class="btn btn-secondary btn-small" data-action="select-project" data-id="${esc(project.id)}">Open</button></td></tr>`).join('');
    return `${pageHead('Projects', 'Create and organize project workspaces inside this organization.', `<button class="btn btn-primary" data-action="create-project">＋ Create project</button>`)}${panel('All projects', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Project</th><th>Slug</th><th>Status</th><th>Created</th><th></th></tr></thead><tbody>${rows || `<tr><td colspan="5" class="empty-row">No projects yet. Create one to start deploying resources.</td></tr>`}</tbody></table></div>`, `${state.projects.length} projects`)}`;
  }

  async function pageResources() {
    if (!state.project) return `${pageHead('Resources', 'Deploy and manage infrastructure resources.')}<div class="empty-state"><div class="empty-icon">${svg('projects')}</div><h3>Create a project first</h3><p>Resources belong to a project. Create a project to launch your first compute instance.</p><button class="btn btn-primary" data-action="create-project">Create project</button></div>`;
    const result = await api(`${projectBase()}/resources`);
    state.resources = result.items || [];
    const rows = state.resources.map((r) => `<tr><td><span class="strong">${esc(r.name)}</span><div class="muted mono">${esc(r.resource_type)} · ${esc(String(r.id).slice(0, 8))}</div></td><td>${esc(r.provider)}</td><td>${esc(r.region)}</td><td>${fmtNumber(r.quantity)}</td><td>${statusBadge(r.status)}</td><td>${fmtDate(r.updated_at)}</td><td>${['pending','provisioning','active','failed'].includes(r.status) ? `<button class="btn btn-danger btn-small" data-action="delete-resource" data-id="${esc(r.id)}">Delete</button>` : ''}</td></tr>`).join('');
    return `${pageHead('Resources', `Inventory and lifecycle for project ${state.project.name}.`, `<button class="btn btn-primary" data-action="create-resource">＋ Launch instance</button>`)}${panel('Resource inventory', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Name / type</th><th>Provider</th><th>Region</th><th>Qty</th><th>Status</th><th>Updated</th><th></th></tr></thead><tbody>${rows || `<tr><td colspan="7" class="empty-row">No resources have been created in this project.</td></tr>`}</tbody></table></div>`, `${state.resources.length} resources · ${state.project.name}`)}<div class="notice warn">A resource request is asynchronous. A successful API response means the inventory record and job were accepted; watch the status until it becomes active or failed. For real VMs, the libvirt host agent and dynamic placement must be configured.</div>`;
  }

  async function pageTeam() {
    const [memberResult, inviteResult, projectResult] = await Promise.all([
      api(`${orgBase()}/members?page_size=100`).then((value) => ({ value })).catch((error) => ({ error })),
      api(`${orgBase()}/invitations?page_size=100`).then((value) => ({ value })).catch((error) => ({ error })),
      state.project
        ? api(`${orgBase()}/projects/${encodeURIComponent(state.project.id)}/members?page_size=100`).then((value) => ({ value })).catch((error) => ({ error }))
        : Promise.resolve({ value: { items: [] } }),
    ]);

    const canReadOrganizationIAM = Boolean(memberResult.value && inviteResult.value);
    state.members = memberResult.value?.items || [];
    state.invitations = inviteResult.value?.items || [];
    state.projectMembers = projectResult.value?.items || [];
    const self = state.members.find((member) => member.user_id === state.user?.id);
    const projectSelf = state.projectMembers.find((member) => member.user_id === state.user?.id);
    const canManageOrganizationIAM = canReadOrganizationIAM && Boolean(
      self?.is_root_user || self?.roles?.includes('owner') || self?.roles?.includes('admin')
    );
    const canGrantAuditor = Boolean(self?.is_root_user || self?.roles?.includes('owner'));
    const canManageProjectIAM = canManageOrganizationIAM || Boolean(projectSelf?.roles?.includes('admin'));

    const rows = state.members.map((m) => {
      const root = Boolean(m.is_root_user);
      const targetIsAdmin = (m.roles || []).includes('admin');
      const actions = root
        ? '<span class="status status-active">Protected root</span>'
        : !canManageOrganizationIAM || (targetIsAdmin && !canGrantAuditor)
          ? '<span class="muted">View only</span>'
          : `<button class="btn btn-secondary btn-small" data-action="change-role" data-user="${esc(m.user_id)}" data-email="${esc(m.email || '')}" data-roles="${esc((m.roles || []).join(','))}" data-can-audit="${canGrantAuditor ? 'true' : 'false'}" data-can-admin="${canGrantAuditor ? 'true' : 'false'}">Role</button> ${m.status === 'active' ? `<button class="btn btn-danger btn-small" data-action="member-status" data-user="${esc(m.user_id)}" data-status="suspended">Suspend</button><button class="btn btn-danger btn-small" data-action="member-remove" data-user="${esc(m.user_id)}">Remove</button>` : m.status === 'suspended' ? `<button class="btn btn-secondary btn-small" data-action="member-status" data-user="${esc(m.user_id)}" data-status="reactivated">Reactivate</button><button class="btn btn-danger btn-small" data-action="member-remove" data-user="${esc(m.user_id)}">Remove</button>` : ''}`;
      return `<tr><td><span class="strong">${esc(m.display_name || m.email || m.user_id)}</span><div class="muted">${esc(m.email || m.user_id)}</div>${root ? '<div class="muted">Original account creator · cannot be removed or demoted</div>' : ''}</td><td>${(m.roles || []).map((role) => `<span class="status">${esc(role)}</span>`).join(' ')}</td><td>${statusBadge(m.status)}</td><td>${fmtDate(m.joined_at || m.created_at)}</td><td>${actions}</td></tr>`;
    }).join('');
    const inviteRows = state.invitations.map((i) => `<tr><td>${esc(i.email)}</td><td>${esc(i.role_key)}</td><td>${statusBadge(i.status)}</td><td>${fmtDate(i.expires_at)}</td><td>${canManageOrganizationIAM && i.status === 'pending' ? `<button class="btn btn-secondary btn-small" data-action="resend-invite" data-id="${esc(i.id)}">Resend</button><button class="btn btn-danger btn-small" data-action="revoke-invite" data-id="${esc(i.id)}">Revoke</button>` : ''}</td></tr>`).join('');

    const projectRows = state.projectMembers.map((m) => {
      const actions = m.is_project_creator
        ? '<span class="status status-active">Project creator</span>'
        : !canManageProjectIAM
          ? '<span class="muted">View only</span>'
          : `<button class="btn btn-secondary btn-small" data-action="project-member-role" data-user="${esc(m.user_id)}" data-email="${esc(m.email || '')}" data-roles="${esc((m.roles || []).join(','))}">Role</button> ${m.status === 'active' ? `<button class="btn btn-danger btn-small" data-action="project-member-status" data-user="${esc(m.user_id)}" data-status="suspended">Suspend</button>` : m.status === 'suspended' ? `<button class="btn btn-secondary btn-small" data-action="project-member-status" data-user="${esc(m.user_id)}" data-status="reactivated">Reactivate</button>` : ''} <button class="btn btn-danger btn-small" data-action="project-member-remove" data-user="${esc(m.user_id)}">Remove</button>`;
      return `<tr><td><span class="strong">${esc(m.display_name || m.email || m.user_id)}</span><div class="muted">${esc(m.email || m.user_id)}</div></td><td>${(m.roles || []).map((role) => `<span class="status">${esc(role)}</span>`).join(' ')}</td><td>${statusBadge(m.status)}</td><td>${actions}</td></tr>`;
    }).join('');

    const orgPanel = canReadOrganizationIAM
      ? `<div class="grid section-grid">${panel('Organization IAM users', `<div class="table-wrap"><table class="data-table"><thead><tr><th>User</th><th>Organization roles</th><th>Status</th><th>Joined</th><th></th></tr></thead><tbody>${rows || '<tr><td colspan="5" class="empty-row">No members found.</td></tr>'}</tbody></table></div>`, `${state.members.length} users`)}${panel('Pending invitations', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Email</th><th>Role</th><th>Status</th><th>Expires</th><th></th></tr></thead><tbody>${inviteRows || '<tr><td colspan="5" class="empty-row">No invitations found.</td></tr>'}</tbody></table></div>`, `${state.invitations.length} invitations`)}</div>`
      : '<div class="notice">Your current role does not include organization member or invitation listing. A project administrator can still manage the members of a project they administer below. Ask the Account root or an organization admin to manage IAM invitations.</div>';

    const projectPanel = state.project
      ? panel(`Project access · ${esc(state.project.name)}`, `<div class="table-wrap"><table class="data-table"><thead><tr><th>User</th><th>Project roles</th><th>Status</th><th></th></tr></thead><tbody>${rowsForProject(projectRows, projectResult.error)}</tbody></table></div>`, `${canManageOrganizationIAM ? '<button class="btn btn-secondary btn-small" data-action="project-member-add">＋ Add existing organization user</button> · ' : ''}Project roles are independent of organization roles. ${canManageOrganizationIAM ? 'Invite users at organization level first, then grant project access.' : 'New users must first be invited to the organization by its root/admin.'}`)
      : panel('Project access', '<div class="inline-empty">Create or select a project before assigning project-scoped roles.</div>');

    const invitationButton = canManageOrganizationIAM
      ? '<button class="btn btn-primary" data-action="invite-member">＋ Invite IAM user</button>'
      : '';
    const rootNote = canManageOrganizationIAM
      ? 'The first user who creates this organization is its protected Account root. Root and organization admins can invite IAM users. The root alone can grant the security-auditor role.'
      : 'Project access is managed separately from organization membership. The Account root or an organization admin controls organization invitations.';
    return `${pageHead('Team & IAM', 'Manage account users, organization roles and project-scoped permissions.', invitationButton)}<div class="notice">${rootNote} Each invited user signs in with their own Keycloak identity; passwords are never shared. Invitation acceptance requires the invited email to be verified.</div>${orgPanel}<div style="height:16px"></div>${projectPanel}`;
  }

  function rowsForProject(projectRows, error) {
    if (error) return '<tr><td colspan="4" class="empty-row">Your current role does not include project member management.</td></tr>';
    return projectRows || '<tr><td colspan="4" class="empty-row">No project-specific members. Add active organization members and assign least-privilege project roles.</td></tr>';
  }

  async function pageAudit() {
    const filters = state.auditFilters || {};
    const query = new URLSearchParams({ page_size: '50' });
    for (const key of ['actor_user_id', 'target_user_id', 'action', 'from', 'to']) {
      if (filters[key]) query.set(key, filters[key]);
    }
    if (filters.page_token) query.set('page_token', filters.page_token);
    const page = await api(`${orgBase()}/audit-events?${query.toString()}`);
    state.auditEvents = filters.page_token
      ? [...state.auditEvents, ...(page.items || [])]
      : (page.items || []);
    const rows = state.auditEvents.map((event) => {
      const details = Object.entries(event.metadata || {}).map(([key, value]) => `${human(key)}: ${typeof value === 'object' ? JSON.stringify(value) : String(value)}`).join(' · ');
      return `<tr><td>${fmtDate(event.occurred_at)}</td><td><span class="strong">${esc(event.action)}</span><div class="muted">${esc(event.source)}</div></td><td class="mono">${esc(event.actor_user_id || 'system')}</td><td class="mono">${esc(event.target_user_id || '—')}</td><td>${esc(details || event.resource_id || event.project_id || '—')}</td></tr>`;
    }).join('');
    const filtersForm = `<form data-form="audit-filter" class="form-grid"><label class="field"><span>Action</span><input name="action" value="${esc(filters.action || '')}" placeholder="organization.invitation.created"></label><label class="field"><span>Actor user ID</span><input name="actor_user_id" value="${esc(filters.actor_user_id || '')}" placeholder="UUID"></label><label class="field"><span>Target user ID</span><input name="target_user_id" value="${esc(filters.target_user_id || '')}" placeholder="UUID"></label><label class="field"><span>From (RFC3339)</span><input name="from" value="${esc(filters.from || '')}" placeholder="2026-12-01T00:00:00Z"></label><label class="field"><span>To (RFC3339)</span><input name="to" value="${esc(filters.to || '')}" placeholder="2026-12-07T23:59:59Z"></label><div class="form-actions"><button class="btn btn-primary" type="submit">Apply filters</button><button class="btn btn-secondary" type="button" data-action="audit-clear">Clear</button></div></form>`;
    return `${pageHead('Audit history', 'Read-only, append-only history for IAM changes, invitations and resource lifecycle operations.', '<button class="btn btn-secondary" data-action="refresh">↻ Refresh</button>')}${panel('Filter events', filtersForm, 'Only users with audit.events.read can view this organization-wide history.')}${panel('Organization activity', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Time</th><th>Action / source</th><th>Actor</th><th>Target</th><th>Details</th></tr></thead><tbody>${rows || '<tr><td colspan="5" class="empty-row">No audit events match these filters.</td></tr>'}</tbody></table></div>${page.next_page_token ? '<div class="form-actions"><button class="btn btn-secondary" data-action="audit-next" data-token="'+esc(page.next_page_token)+'">Load more</button></div>' : ''}`, `${state.auditEvents.length} events loaded`)}`;
  }

  async function pageCompute() {
    const result = await api(`${orgBase()}/compute/hosts`);
    state.hosts = result.items || [];
    const rows = state.hosts.map((host) => `<tr><td><span class="strong">${esc(host.name)}</span><div class="muted mono">${esc(host.server_name)}</div></td><td>${esc(host.region)}</td><td>${statusBadge(host.status)}</td><td>${fmtNumber(host.capacity?.available_vcpus)} / ${fmtNumber(host.capacity?.total_vcpus)} vCPU</td><td>${fmtNumber(host.capacity?.available_memory_mib)} / ${fmtNumber(host.capacity?.total_memory_mib)} MiB</td><td>${fmtDate(host.last_heartbeat_at)}</td><td><button class="btn btn-secondary btn-small" data-action="host-status" data-id="${esc(host.id)}" data-status="${esc(host.status)}">Status</button></td></tr>`).join('');
    return `${pageHead('Compute hosts', 'Register hypervisor hosts and inspect their reported capacity.', `<button class="btn btn-primary" data-action="register-host">＋ Register host</button>`)}<div class="notice warn">A host must run the host-agent binary with a valid TLS certificate and enrollment token. Registering a host here does not install or start the agent.</div>${panel('Compute fleet', `<div class="table-wrap"><table class="data-table"><thead><tr><th>Host</th><th>Region</th><th>Status</th><th>Available / total CPU</th><th>Available / total memory</th><th>Last heartbeat</th><th></th></tr></thead><tbody>${rows || `<tr><td colspan="7" class="empty-row">No compute hosts registered for this organization.</td></tr>`}</tbody></table></div>`, `${state.hosts.filter((h) => h.status === 'online').length} online · ${state.hosts.length} total`)}`;
  }

  async function pageQuotas() {
    const quotas = await api(`${orgBase()}/quotas`);
    state.quotas = quotas.items || [];
    state.usage = null;
    const cards = state.quotas.map((q) => {
      const limit = q.effective_limit ?? q.organization_limit ?? q.project_limit;
      const allocated = Number(q.allocated ?? q.organization_allocated ?? 0);
      const reserved = Number(q.reserved ?? q.organization_reserved ?? 0);
      const current = allocated + reserved;
      const pct = limit && Number(limit) > 0 ? Math.min(100, (current / Number(limit)) * 100) : 0;
      return `<div class="quota-card"><div class="quota-name">${esc(q.description || q.resource_key)}</div><div class="quota-caption">${esc(q.resource_key)} · ${esc(q.unit)}</div><div class="quota-number"><strong>${fmtNumber(current)}</strong><span>/ ${limit == null ? 'not configured' : fmtNumber(limit)}</span></div><div class="progress"><span style="width:${pct.toFixed(1)}%"></span></div><div class="quota-foot"><span>${fmtNumber(allocated)} allocated</span><span>${fmtNumber(reserved)} reserved</span></div><div class="quota-actions"><button class="btn btn-secondary btn-small" data-action="set-quota" data-resource-key="${esc(q.resource_key)}" data-limit="${limit == null ? '' : esc(limit)}">${limit == null ? 'Configure limit' : 'Edit limit'}</button></div></div>`;
    }).join('');
    return `${pageHead('Quotas & usage', 'Monitor organization resource limits, allocated capacity and active reservations.')}${state.quotas.length ? `<div class="quota-grid">${cards}</div>` : `<div class="empty-state"><h3>No quota definitions returned</h3><p>Quota policies may need to be configured for this organization before provisioning.</p></div>`}<div class="notice">Allocated and reserved values are sourced from the quota ledger. Detailed historical usage is available through project metering endpoints.</div>`;
  }

  function pageAccount() {
    return `${pageHead('Account', 'Your authenticated MyCloud identity and current workspace.')}${panel('Identity profile', `<div class="host-metrics"><div class="metric-mini"><strong>${esc(state.user?.display_name || '—')}</strong><span>Display name</span></div><div class="metric-mini"><strong>${esc(state.user?.email || '—')}</strong><span>Email</span></div><div class="metric-mini"><strong>${statusBadge(state.user?.status)}</strong><span>Account status</span></div></div><div class="notice ${state.user?.email_verified ? 'success' : 'warn'}">Email verification: ${state.user?.email_verified ? 'verified' : 'not verified'}. Verified email is required for invitation acceptance.</div><div class="form-actions"><button class="btn btn-secondary" data-action="logout">Sign out</button></div>`, `Identity is managed by Keycloak`)}`;
  }

  function openQuotaModal(button) {
    const resourceKey = button.dataset.resourceKey || '';
    const current = button.dataset.limit || '';
    showModal('Configure organization quota', `<form data-form="set-quota"><input type="hidden" name="resource_key" value="${esc(resourceKey)}"><div class="notice">This is a hard organization-level ceiling. The API checks current allocated and reserved usage before accepting a lower limit.</div><label class="field"><span>Resource</span><input value="${esc(resourceKey)}" disabled></label><label class="field" style="margin-top:13px"><span>Hard limit (${esc(resourceKey)})</span><input name="hard_limit" type="number" min="0" max="9007199254740991" step="1" value="${esc(current)}" required></label><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Save quota</button></div></form>`);
  }

  function openOrgModal() {
    showModal('Create organization', `<form data-form="create-organization"><div class="form-grid"><label class="field"><span>Organization name</span><input name="name" required maxlength="100" placeholder="Acme Cloud"></label><label class="field"><span>Slug</span><input name="slug" required maxlength="63" pattern="[a-z0-9]+(-[a-z0-9]+)*" placeholder="acme-cloud"></label></div><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Create organization</button></div></form>`);
  }

  function openProjectModal() {
    showModal('Create project', `<form data-form="create-project"><label class="field"><span>Project name</span><input name="name" required maxlength="100" placeholder="Production platform"></label><label class="field" style="margin-top:13px"><span>Project slug</span><input name="slug" required maxlength="63" pattern="[a-z0-9]+(-[a-z0-9]+)*" placeholder="production-platform"></label><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Create project</button></div></form>`);
  }

  function openInviteModal() {
    const self = state.members.find((member) => member.user_id === state.user?.id);
    const canGrantPrivilegedRoles = Boolean(self?.is_root_user || self?.roles?.includes('owner'));
    const adminOption = canGrantPrivilegedRoles ? '<option value="admin">Admin — organization administration</option>' : '';
    const auditOption = canGrantPrivilegedRoles ? '<option value="security_auditor">Security auditor — read-only audit history</option>' : '';
    showModal('Invite an IAM user', `<form data-form="invite-member"><label class="field"><span>Work email</span><input type="email" name="email" required maxlength="254" placeholder="teammate@example.com"></label><label class="field" style="margin-top:13px"><span>Organization role</span><select name="role_key"><option value="member">Member — no project permissions until assigned</option>${adminOption}<option value="billing_admin">Billing admin — quota and billing administration</option>${auditOption}</select></label><div class="notice">An invitation email is queued. The recipient registers or signs in with their own identity, verifies this email, and accepts the invitation. Assign project roles separately for least privilege.</div><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Send invitation</button></div></form>`);
  }

  function openProjectMemberModal() {
    const already = new Set(state.projectMembers.map((member) => member.user_id));
    const eligible = state.members.filter((member) => member.status === 'active' && !already.has(member.user_id));
    if (!eligible.length) { toast('All active organization users are already in this project. Invite the user to the organization first if needed.', 'info'); return; }
    const options = eligible.map((member) => `<option value="${esc(member.user_id)}">${esc(member.email || member.display_name || member.user_id)}</option>`).join('');
    showModal(`Add a user to ${state.project.name}`, `<form data-form="project-member-add"><label class="field"><span>Organization user</span><select name="user_id" required>${options}</select></label><label class="field" style="margin-top:13px"><span>Project role</span><select name="role_key"><option value="viewer">Viewer — read project information</option><option value="developer">Developer — operate project workloads</option><option value="admin">Admin — manage project access</option></select></label><div class="notice">Only existing active organization users can be added. Project permissions do not automatically grant organization administration.</div><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Grant project access</button></div></form>`);
  }

  function openProjectMemberRoleModal(button) {
    const roles = (button.dataset.roles || '').split(',').filter(Boolean);
    const current = roles[0] || 'viewer';
    showModal('Change project role', `<div class="muted" style="margin-bottom:12px">${esc(button.dataset.email || button.dataset.user)}</div><form data-form="project-member-role"><input type="hidden" name="user_id" value="${esc(button.dataset.user)}"><label class="field"><span>Project role</span><select name="role_key"><option value="viewer" ${current === 'viewer' ? 'selected' : ''}>Viewer</option><option value="developer" ${current === 'developer' ? 'selected' : ''}>Developer</option><option value="admin" ${current === 'admin' ? 'selected' : ''}>Admin</option></select></label><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Update project role</button></div></form>`);
  }

  function openHostModal() {
    showModal('Register compute host', `<form data-form="register-host"><div class="form-grid"><label class="field"><span>Host name</span><input name="name" required pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,62}" placeholder="compute-01"></label><label class="field"><span>Region</span><input name="region" required value="local-1" pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,63}"></label><label class="field full"><span>Agent HTTPS URL</span><input type="url" name="agent_url" required placeholder="https://compute-01.internal:9443"></label><label class="field full"><span>TLS server name (DNS SAN)</span><input name="server_name" required placeholder="compute-01.internal"></label></div><div class="notice warn">The endpoint must use HTTPS. The returned enrollment token is displayed once; copy it to the host agent's protected environment file.</div><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Register host</button></div></form>`);
  }

  function openResourceModal() {
    if (!state.project) { toast('Create a project before launching a resource.', 'error'); state.page = 'projects'; renderPage(); return; }
    const mode = state.config.provisioning_mode || 'unconfigured';
    const providerOptions = mode === 'mock'
      ? '<option value="mock">Mock (development only)</option>'
      : mode === 'libvirt'
        ? '<option value="libvirt">KVM / libvirt</option>'
        : '<option value="" selected disabled>Provisioning provider not configured</option>';
    const providerNotice = mode === 'unconfigured'
      ? '<div class="notice error">The provisioning worker is currently disabled. Set PROVISIONING_ENABLE_MOCK=true for local mock testing, or configure the libvirt provider in .env, then restart the worker and API.</div>'
      : mode === 'mock'
        ? '<div class="notice warn">Development mock mode creates a simulated resource; it does not create a real virtual machine.</div>'
        : '<div class="notice warn">Real VM provisioning requires an enabled libvirt provider, valid worker mTLS, a registered online host when dynamic placement is enabled, and a matching base image on the host.</div>';
    showModal('Launch compute instance', `<form data-form="create-resource"><input type="hidden" name="idempotency_key" value="console-${token()}">
      <label class="field"><span>Instance name</span><input name="name" required maxlength="128" placeholder="web-01"></label>
      <div class="form-grid" style="margin-top:13px"><label class="field"><span>Provider</span><select name="provider" required>${providerOptions}</select></label><label class="field"><span>Region</span><input name="region" required value="local-1"></label>
      <label class="field"><span>vCPU</span><input name="vcpus" type="number" min="1" max="64" value="2" required></label><label class="field"><span>Memory (MiB)</span><input name="memory_mib" type="number" min="256" max="1048576" step="256" value="2048" required></label>
      <label class="field"><span>Disk (GiB)</span><input name="disk_gib" type="number" min="1" max="10000" value="20" required></label><label class="field"><span>Base image (.qcow2)</span><input name="image" required value="ubuntu-24.04-server.qcow2"></label>
      </div><label class="field" style="margin-top:13px"><span>Libvirt network</span><input name="network" value="default" required></label>
      ${providerNotice}
      <div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit" ${mode === 'unconfigured' ? 'disabled' : ''}>Submit launch request</button></div></form>`);
  }

  function openRoleModal(button) {
    const roles = (button.dataset.roles || '').split(',').filter(Boolean);
    const current = roles[0] || 'member';
    showModal('Manage organization member', `<div class="muted" style="margin-bottom:12px">${esc(button.dataset.email || button.dataset.user)}</div><form data-form="change-role"><input type="hidden" name="user_id" value="${esc(button.dataset.user)}"><label class="field"><span>Role</span><select name="role_key"><option value="member" ${current === 'member' ? 'selected' : ''}>Member</option>${button.dataset.canAdmin === 'true' ? `<option value="admin" ${current === 'admin' ? 'selected' : ''}>Admin</option>` : ''}<option value="billing_admin" ${current === 'billing_admin' ? 'selected' : ''}>Billing admin</option>${button.dataset.canAudit === 'true' ? `<option value="security_auditor" ${current === 'security_auditor' ? 'selected' : ''}>Security auditor</option>` : ''}</select></label><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Update role</button></div></form>`);
  }

  function openHostStatusModal(button) {
    showModal('Change host scheduling status', `<form data-form="host-status"><input type="hidden" name="host_id" value="${esc(button.dataset.id)}"><label class="field"><span>Host status</span><select name="status"><option value="online" ${button.dataset.status === 'online' ? 'selected' : ''}>Online — eligible for placement</option><option value="draining" ${button.dataset.status === 'draining' ? 'selected' : ''}>Draining — stop new placements</option><option value="disabled" ${button.dataset.status === 'disabled' ? 'selected' : ''}>Disabled — unavailable</option></select></label><div class="form-actions"><button type="button" class="btn btn-secondary" data-action="close-modal">Cancel</button><button class="btn btn-primary" type="submit">Save status</button></div></form>`);
  }

  async function handleForm(form) {
    const values = Object.fromEntries(new FormData(form).entries());
    const submit = form.querySelector('[type="submit"]');
    if (submit) { submit.disabled = true; submit.textContent = 'Working…'; }
    try {
      switch (form.dataset.form) {
        case 'create-organization': {
          const result = await api('/organizations', { method: 'POST', body: JSON.stringify({ name: values.name.trim(), slug: values.slug.trim() }) });
          await loadIdentity();
          state.organization = state.organizations.find((org) => org.id === result.id) || result;
          sessionStorage.setItem('mycloud.console.organization_id', state.organization.id);
          state.page = 'overview'; toast('Organization created.'); break;
        }
        case 'create-project': {
          const result = await api(`${orgBase()}/projects`, { method: 'POST', body: JSON.stringify({ name: values.name.trim(), slug: values.slug.trim() }) });
          await loadProjects(); state.project = state.projects.find((project) => project.id === result.id) || result;
          sessionStorage.setItem('mycloud.console.project_id', state.project.id); state.page = 'projects'; toast('Project created.'); break;
        }
        case 'invite-member': {
          await api(`${orgBase()}/invitations`, { method: 'POST', body: JSON.stringify({ email: values.email.trim(), role_key: values.role_key }) });
          toast('Invitation queued for email delivery.'); state.page = 'team'; break;
        }
        case 'project-member-add': {
          await api(`${orgBase()}/projects/${encodeURIComponent(state.project.id)}/members`, { method: 'POST', body: JSON.stringify({ user_id: values.user_id, role_key: values.role_key }) });
          toast('Project access granted.'); state.page = 'team'; break;
        }
        case 'project-member-role': {
          await api(`${orgBase()}/projects/${encodeURIComponent(state.project.id)}/members/${encodeURIComponent(values.user_id)}/role`, { method: 'PATCH', body: JSON.stringify({ role_key: values.role_key }) });
          toast('Project role updated.'); state.page = 'team'; break;
        }
        case 'audit-filter': {
          state.auditFilters = Object.fromEntries(['actor_user_id', 'target_user_id', 'action', 'from', 'to'].map((key) => [key, String(values[key] || '').trim()]).filter(([, value]) => value));
          state.auditEvents = []; state.page = 'audit'; break;
        }
        case 'register-host': {
          const registration = await api(`${orgBase()}/compute/hosts`, { method: 'POST', body: JSON.stringify({ name: values.name.trim(), region: values.region.trim(), agent_url: values.agent_url.trim(), server_name: values.server_name.trim() }) });
          closeModal();
          const host = registration.host || {};
          showModal('Host registered — save this token', `<div class="notice warn">This enrollment token is shown only once. Copy it now and store it in the root-owned host-agent environment file. Do not commit it or paste it into logs.</div><div class="token-box" id="enrollment-token">${esc(registration.enrollment_token || '')}</div><div class="form-actions"><button class="btn btn-secondary" data-action="copy-token">Copy token</button><button class="btn btn-primary" data-action="close-modal">Done</button></div><p class="field-help">Host ID: <span class="mono">${esc(host.id || '')}</span></p>`);
          state.page = 'compute'; toast('Compute host registered.'); return;
        }
        case 'set-quota': {
          const hardLimit = Number(values.hard_limit);
          if (!Number.isSafeInteger(hardLimit) || hardLimit < 0) throw new Error('Quota limit must be a non-negative safe integer.');
          await api(`${orgBase()}/quotas/${encodeURIComponent(values.resource_key)}`, { method: 'PUT', body: JSON.stringify({ hard_limit: hardLimit }) });
          toast(`Quota updated: ${values.resource_key}.`); state.page = 'quotas'; break;
        }
        case 'create-resource': {
          const payload = {
            resource_type: 'compute.instance', resource_key: 'compute.instances', name: values.name.trim(),
            provider: values.provider, region: values.region.trim(), quantity: 1,
            idempotency_key: values.idempotency_key,
            metadata: { compute: { vcpus: Number(values.vcpus), memory_mib: Number(values.memory_mib), disk_gib: Number(values.disk_gib), image: values.image.trim(), network: values.network.trim() } },
          };
          await api(`${projectBase()}/resources`, { method: 'POST', body: JSON.stringify(payload) });
          toast('Instance request accepted. Track its provisioning status in Resources.'); state.page = 'resources'; break;
        }
        case 'change-role': {
          await api(`${orgBase()}/members/${encodeURIComponent(values.user_id)}/role`, { method: 'PATCH', body: JSON.stringify({ role_key: values.role_key }) });
          toast('Member role updated.'); state.page = 'team'; break;
        }
        case 'host-status': {
          await api(`${orgBase()}/compute/hosts/${encodeURIComponent(values.host_id)}/status`, { method: 'PATCH', body: JSON.stringify({ status: values.status }) });
          toast('Compute host status updated.'); state.page = 'compute'; break;
        }
      }
      closeModal(); await renderPage();
    } catch (error) {
      toast(errorMessage(error), 'error');
      if (submit) { submit.disabled = false; submit.textContent = 'Try again'; }
    }
  }

  async function logout() {
    clearSession(); sessionStorage.removeItem(TX_KEY); state.user = null; state.organizations = []; state.organization = null; state.project = null;
    renderLogin('You have signed out.');
  }

  async function handleAction(button) {
    const action = button.dataset.action;
    switch (action) {
      case 'reload': return window.location.reload();
      case 'login': return beginLogin('login');
      case 'register': return beginLogin('register');
      case 'logout': return logout();
      case 'close-modal': return closeModal();
      case 'navigate': state.page = button.dataset.page; state.mobileOpen = false; return renderPage();
      case 'refresh':
        if (state.page === 'audit') { state.auditFilters = { ...(state.auditFilters || {}) }; delete state.auditFilters.page_token; state.auditEvents = []; }
        return renderPage();
      case 'create-organization': return openOrgModal();
      case 'create-project': return openProjectModal();
      case 'invite-member': return openInviteModal();
      case 'project-member-add': return openProjectMemberModal();
      case 'project-member-role': return openProjectMemberRoleModal(button);
      case 'audit-clear': state.auditFilters = {}; state.auditEvents = []; return renderPage();
      case 'audit-next': state.auditFilters = { ...(state.auditFilters || {}), page_token: button.dataset.token }; return renderPage();
      case 'register-host': return openHostModal();
      case 'create-resource': return openResourceModal();
      case 'set-quota': return openQuotaModal(button);
      case 'change-role': return openRoleModal(button);
      case 'host-status': return openHostStatusModal(button);
      case 'member-remove': {
        if (!window.confirm('Remove this user from the organization? This also removes their project access and role bindings.')) return;
        try { await api(`${orgBase()}/members/${encodeURIComponent(button.dataset.user)}`, { method: 'DELETE' }); toast('Organization member removed.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'member-status': {
        const operation = button.dataset.status === 'suspended' ? 'suspend' : 'reactivate';
        if (!window.confirm(`${operation === 'suspend' ? 'Suspend' : 'Reactivate'} this organization member?`)) return;
        try { await api(`${orgBase()}/members/${encodeURIComponent(button.dataset.user)}/${operation}`, { method: 'POST' }); toast(operation === 'suspend' ? 'Member suspended.' : 'Member reactivated.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'project-member-status': {
        const operation = button.dataset.status === 'suspended' ? 'suspend' : 'reactivate';
        if (!window.confirm(`${operation === 'suspend' ? 'Suspend' : 'Reactivate'} this project member?`)) return;
        try { await api(`${orgBase()}/projects/${encodeURIComponent(state.project.id)}/members/${encodeURIComponent(button.dataset.user)}/${operation}`, { method: 'POST' }); toast(operation === 'suspend' ? 'Project member suspended.' : 'Project member reactivated.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'project-member-remove': {
        if (!window.confirm('Remove this user from the selected project? Their organization membership will remain unchanged.')) return;
        try { await api(`${orgBase()}/projects/${encodeURIComponent(state.project.id)}/members/${encodeURIComponent(button.dataset.user)}`, { method: 'DELETE' }); toast('Project access removed.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'user-menu': state.menuOpen = !state.menuOpen; return renderPage();
      case 'account': state.page = 'account'; state.menuOpen = false; return renderPage();
      case 'mobile-toggle': state.mobileOpen = !state.mobileOpen; return renderPage();
      case 'mobile-close': state.mobileOpen = false; return renderPage();
      case 'select-project': state.project = state.projects.find((p) => p.id === button.dataset.id) || null; if (state.project) sessionStorage.setItem('mycloud.console.project_id', state.project.id); state.page = 'resources'; return renderPage();
      case 'delete-resource': {
        if (!window.confirm('Submit an asynchronous deletion request for this resource?')) return;
        try { await api(`${projectBase()}/resources/${encodeURIComponent(button.dataset.id)}/transitions`, { method: 'POST', body: JSON.stringify({ to_status: 'deleting' }) }); toast('Resource deletion queued.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'resend-invite': {
        try { await api(`${orgBase()}/invitations/${encodeURIComponent(button.dataset.id)}/resend`, { method: 'POST' }); toast('Invitation resent.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'revoke-invite': {
        if (!window.confirm('Revoke this pending invitation? Its existing acceptance link will stop working.')) return;
        try { await api(`${orgBase()}/invitations/${encodeURIComponent(button.dataset.id)}`, { method: 'DELETE' }); toast('Invitation revoked.'); await renderPage(); }
        catch (error) { toast(errorMessage(error), 'error'); }
        return;
      }
      case 'copy-token': {
        const value = document.getElementById('enrollment-token')?.textContent || '';
        try { await navigator.clipboard.writeText(value); toast('Enrollment token copied.'); }
        catch { toast('Clipboard access is unavailable. Select and copy the token manually.', 'error'); }
        return;
      }
    }
  }

  document.addEventListener('click', (event) => {
    const button = event.target.closest('[data-action]');
    if (button) { event.preventDefault(); handleAction(button).catch((error) => toast(errorMessage(error), 'error')); }
  });
  document.addEventListener('submit', (event) => {
    const form = event.target.closest('form[data-form]');
    if (!form) return;
    event.preventDefault(); handleForm(form);
  });
  document.addEventListener('change', (event) => {
    if (event.target.id === 'org-select') {
      state.organization = state.organizations.find((org) => org.id === event.target.value) || null;
      if (state.organization) sessionStorage.setItem('mycloud.console.organization_id', state.organization.id);
      state.page = 'overview'; renderPage().catch((error) => toast(errorMessage(error), 'error'));
    }
  });

  async function start() {
    captureInvitationToken();
    state.config = await fetch('/console-config.json', { cache: 'no-store' }).then((r) => { if (!r.ok) throw new Error('MyCloud console configuration is unavailable.'); return r.json(); });
    try { await handleCallback(); } catch (error) { renderLogin(errorMessage(error)); return; }
    if (!accessToken()) return renderLogin();
    try {
      await loadIdentity();
      await acceptPendingInvitation();
      if (!state.organization) return renderOnboarding();
      await renderPage();
    } catch (error) {
      clearSession(); renderLogin(errorMessage(error));
    }
  }

  start().catch((error) => {
    app.innerHTML = `<div class="onboarding"><div class="onboarding-card panel"><h1>MyCloud console could not start</h1><div class="notice error">${esc(errorMessage(error))}</div><p>Check the API process and browser network panel, then reload.</p><button class="btn btn-secondary" data-action="reload">Reload console</button></div></div>`;
  });
})();
