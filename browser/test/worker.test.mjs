import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';

import { readInspectionRequest, observePackageInspection } from '../observe-package-access.mjs';

const now = new Date('2026-12-05T18:00:00.000Z');
const page = 'https://github.com/orgs/Mavergreen/packages/container/mavericks-vm-images/settings';
const actor = { id: 115089, login: 'maintainer' };
const target = {
  organization_id: 19,
  repository_id: 42,
  repository: 'Mavergreen/product',
  kind: 'package-actions',
  resource_id: 82,
  resource_name: 'mavericks-vm-images',
  app_id: 0,
};
const observation = {
  schema: 'fleet-browser-inspection/v1',
  complete: true,
  state: 'inspected',
  actor,
  page,
  observed_at: now.toISOString(),
  headings: ['Manage Actions access'],
  controls: [{ tag: 'select', options: ['Read', 'Write', 'Admin'] }],
};

function request(overrides = {}) {
  return {
    schema: 'fleet-browser/v1',
    request_id: 'a'.repeat(32),
    mode: 'observe',
    actor,
    target,
    binding: {
      policy_digest: 'b'.repeat(64),
      source_revision: 'c'.repeat(40),
      source_digest: 'd'.repeat(64),
      desired_digest: 'e'.repeat(64),
    },
    role: 'write',
    before_digest: '',
    created_at: now.toISOString(),
    expires_at: new Date(now.getTime() + 300000).toISOString(),
    ...overrides,
  };
}

function wire(r) { return Buffer.from(JSON.stringify(r) + '\n'); }

async function observe(r, inspect) {
  return observePackageInspection(readInspectionRequest(wire(r), now), inspect);
}

test('same-account package settings produce a bound unavailable receipt until role locators are verified', async () => {
  const r = request();
  let calls = 0;
  const reply = await observe(r, async (observedActor) => {
    calls++;
    assert.deepEqual(observedActor, actor);
    return { ...observation, actor: { ...actor, cookie: 'must-not-escape' } };
  });
  assert.equal(calls, 1);
  assert.deepEqual(reply.target, target);
  assert.deepEqual(reply.actor, actor);
  assert.equal(reply.request_digest, createHash('sha256').update(JSON.stringify(r)).digest('hex'));
  assert.equal(reply.state, 'unavailable');
  assert.equal(reply.reason, 'layout-unknown');
  assert.equal(reply.complete, false);
  assert.equal(reply.submitted, false);
  assert.equal(reply.observation, null);
  assert.ok(!JSON.stringify(reply).includes('Manage Actions access'));
  assert.ok(!JSON.stringify(reply).includes('must-not-escape'));
});

test('cross-origin, wrong package and account mismatches cannot attest the actor or invent grants', async () => {
  for (const bad of [
    { ...observation, page: page.replace('github.com', 'example.invalid') },
    { ...observation, page: page.replace('mavericks-vm-images', 'another-package') },
    { ...observation, page: page + '?secret=never-emit' },
    { ...observation, actor: { id: 90, login: 'different-account' } },
  ]) {
    const reply = await observe(request(), async () => bad);
    assert.equal(reply.reason, 'capability-unavailable');
    assert.deepEqual(reply.actor, { id: 0, login: '' });
    assert.ok(!JSON.stringify(reply).includes('different-account'));
    assert.ok(!JSON.stringify(reply).includes('never-emit'));
  }
});

test('an apply request or unknown settings target cannot start an inspector', async () => {
  const noInspect = async () => assert.fail('opened an inspector for an unsupported operation');
  const apply = request({ mode: 'apply', before_digest: 'f'.repeat(64) });
  const app = request({
    role: 'selected-repository',
    target: { ...target, kind: 'app-repositories', app_id: 12, resource_name: 'pins-bot' },
  });
  for (const r of [apply, app, request({ target: { ...target, repository: 'foreign/product' } })]) {
    const result = await observe(r, noInspect);
    assert.equal(result.reason, 'capability-unavailable');
    assert.equal(result.submitted, false);
  }
});

test('noncanonical, incomplete and expired wire data is refused before any browser action', () => {
  const original = JSON.stringify(request());
  assert.throws(() => readInspectionRequest(Buffer.from(original.replace('"mode":"observe"', '"mode":"apply","mode":"observe"') + '\n'), now));
  assert.throws(() => readInspectionRequest(wire(request({ binding: {} })), now));
  assert.throws(() => readInspectionRequest(wire(request()), new Date(now.getTime() + 300000)));
  assert.throws(() => readInspectionRequest(Buffer.from(original + '\n{}\n'), now));
});

test('proved login interaction is typed without claiming a submit', async () => {
  const reply = await observe(request(), async () => ({
    schema: 'fleet-browser-inspection/v1',
    complete: false,
    state: 'needs-interaction',
    reason: 'login-required',
  }));
  assert.equal(reply.state, 'needs-interaction');
  assert.equal(reply.reason, 'login-required');
  assert.equal(reply.needs_interaction, true);
  assert.equal(reply.submitted, false);
});
