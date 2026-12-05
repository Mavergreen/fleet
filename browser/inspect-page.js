// Read-only bootstrap: discover current controls, never interpret them as grants.
(function () {
  const allowed = new Set([
    '/orgs/Mavergreen/packages/container/mavericks-vm-images/settings',
    '/organizations/Mavergreen/settings/installations'
  ]);
  const result = { schema: 'fleet-browser-inspection/v1', complete: false,
    state: 'wrong-page', actor: { id: 0, login: '' },
    page: location.origin + location.pathname, observed_at: new Date().toISOString(),
    headings: [], controls: [] };
  if (location.origin !== 'https://github.com' || !allowed.has(location.pathname.replace(/\/$/, ''))) return JSON.stringify(result);
  if (typeof fleetExpectedActor !== 'object' || !fleetExpectedActor ||
      !Number.isSafeInteger(fleetExpectedActor.id) || fleetExpectedActor.id <= 0 ||
      typeof fleetExpectedActor.login !== 'string' || !fleetExpectedActor.login) {
    result.state = 'expected-actor-required'; return JSON.stringify(result);
  }
  const logins = document.querySelectorAll('meta[name="user-login"]');
  const actors = document.querySelectorAll('meta[name="octolytics-actor-id"]');
  if (logins.length !== 1 || actors.length !== 1) {
    result.state = 'actor-unavailable'; return JSON.stringify(result);
  }
  result.actor.login = String(logins[0].content || '');
  const actorText = String(actors[0].content || '');
  result.actor.id = /^[1-9][0-9]*$/.test(actorText) ? Number(actorText) : 0;
  if (!Number.isSafeInteger(result.actor.id) || result.actor.id === 0) {
    result.state = 'actor-unavailable'; return JSON.stringify(result);
  }
  if (result.actor.login.toLowerCase() !== fleetExpectedActor.login.toLowerCase() || result.actor.id !== fleetExpectedActor.id) {
    result.state = 'wrong-actor'; return JSON.stringify(result);
  }
  if (document.readyState !== 'complete') { result.state = 'page-loading'; return JSON.stringify(result); }
  const main = document.querySelector('main');
  if (!main) { result.state = 'layout-unknown'; return JSON.stringify(result); }
  const text = value => String(value || '').replace(/\s+/g, ' ').trim().slice(0, 240);
  result.headings = Array.from(main.querySelectorAll('h1,h2,h3')).map(el => text(el.textContent)).slice(0, 50);
  const elements = Array.from(main.querySelectorAll('button,a,input,select,summary'));
  for (const el of elements) {
    if (!el.getClientRects().length) continue;
    const tag = el.tagName.toLowerCase();
    const type = String(el.getAttribute('type') || '').toLowerCase();
    if (tag === 'input' && type !== 'checkbox' && type !== 'radio') continue;
    const row = { tag };
    for (const key of ['id', 'name', 'type', 'role', 'aria-label', 'aria-controls', 'data-testid']) {
      const value = el.getAttribute(key); if (value) row[key] = text(value);
    }
    if (tag === 'button' || tag === 'a' || tag === 'summary') row.text = text(el.textContent);
    if (tag === 'input') row.checked = !!el.checked;
    if (el.labels && el.labels.length) row.labels = Array.from(el.labels).map(label => text(label.textContent));
    if (tag === 'select') row.options = Array.from(el.options).map(option => text(option.textContent));
    if (tag === 'a' && el.getAttribute('href')) {
      try { const url = new URL(el.getAttribute('href'), location.href);
        if (url.origin === 'https://github.com') row.href = url.origin + url.pathname;
      } catch (_) { /* An invalid link is not a resource identity. */ }
    }
    result.controls.push(row);
    if (result.controls.length > 500) { result.controls.length = 500; result.state = 'bounded-inspection'; return JSON.stringify(result); }
  }
  result.complete = true; result.state = 'inspected';
  return JSON.stringify(result);
}())
