#!/usr/bin/env node

import { createHash } from 'node:crypto';
import { lstatSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { isAbsolute, join, resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const maxWire = 1 << 20;
const schema = 'fleet-browser/v1';
const inspectionSchema = 'fleet-browser-inspection/v1';
const packageName = 'mavericks-vm-images';
const targetPage = 'https://github.com/orgs/Mavergreen/packages/container/' + packageName + '/settings';
const inspector = fileURLToPath(new URL('./inspect-ui.sh', import.meta.url));

function exactKeys(value, keys) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  return Object.keys(value).length === keys.length && keys.every(key => Object.hasOwn(value, key));
}

function positive(id) {
  return Number.isSafeInteger(id) && id > 0;
}

function name(value) {
  return typeof value === 'string' && value !== '.' && value !== '..' &&
    /^[A-Za-z0-9_.-]{1,100}$/.test(value);
}

function login(value) {
  return typeof value === 'string' && /^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/.test(value);
}

function digest(value) {
  return typeof value === 'string' && /^[a-f0-9]{64}$/.test(value);
}

export function readInspectionRequest(input, now = new Date()) {
  if (!Buffer.isBuffer(input) || !input.length || input.length > maxWire) throw new Error('invalid browser request size');
  const request = JSON.parse(input.toString('utf8'));
  // The broker sends canonical compact struct JSON. Round-tripping also rejects
  // duplicate or case-aliased fields without a parallel JSON tokenizer.
  if (!Buffer.from(JSON.stringify(request) + '\n').equals(input)) throw new Error('invalid browser request encoding');
  const { actor, target, binding, role, mode, before_digest: before } = request;
  if (!exactKeys(request, [
    'schema', 'request_id', 'mode', 'actor', 'target', 'binding', 'role', 'before_digest', 'created_at', 'expires_at',
  ]) || request.schema !== schema || typeof request.request_id !== 'string' || !/^[a-f0-9]{32}$/.test(request.request_id) ||
    !exactKeys(actor, ['id', 'login']) || !positive(actor.id) || !login(actor.login) ||
    !exactKeys(target, ['organization_id', 'repository_id', 'repository', 'kind', 'resource_id', 'resource_name', 'app_id']) ||
    !positive(target.organization_id) || !positive(target.repository_id) || !positive(target.resource_id) ||
    !name(target.resource_name) || typeof target.repository !== 'string' ||
    !exactKeys(binding, ['policy_digest', 'source_revision', 'source_digest', 'desired_digest']) ||
    !digest(binding.policy_digest) || !digest(binding.source_digest) || !digest(binding.desired_digest) ||
    typeof binding.source_revision !== 'string' || !/^[a-f0-9]{40}$/.test(binding.source_revision)) {
    throw new Error('invalid browser request identity');
  }
  const repository = target.repository.split('/');
  if (repository.length !== 2 || !repository.every(name) ||
    (target.kind === 'package-actions' ? role !== 'write' || target.app_id !== 0 :
      target.kind !== 'app-repositories' || role !== 'selected-repository' || !positive(target.app_id)) ||
    (mode === 'observe' ? before !== '' : mode !== 'apply' || !digest(before))) {
    throw new Error('invalid browser request scope');
  }
  const created = Date.parse(request.created_at);
  const expires = Date.parse(request.expires_at);
  if (typeof request.created_at !== 'string' || typeof request.expires_at !== 'string' ||
    !Number.isFinite(created) || !Number.isFinite(expires) ||
    expires <= created || expires - created > 300000 || now.getTime() < created - 30000 || now.getTime() >= expires) {
    throw new Error('stale browser request');
  }
  return { request, digest: createHash('sha256').update(input.subarray(0, -1)).digest('hex') };
}

export async function observePackageInspection(parsed, inspect) {
  const { request } = parsed;
  const reply = {
    schema,
    request_id: request.request_id,
    request_digest: parsed.digest,
    actor: { id: 0, login: '' },
    target: request.target,
    complete: false,
    needs_interaction: false,
    state: 'unavailable',
    observation: null,
    submitted: false,
    reason: 'capability-unavailable',
  };
  const [owner] = request.target.repository.split('/');
  if (request.mode !== 'observe' || owner.toLowerCase() !== 'mavergreen' ||
    request.target.kind !== 'package-actions' || request.target.resource_name !== packageName) {
    return reply;
  }
  const inspected = await inspect(request.actor);
  if (!inspected || inspected.schema !== inspectionSchema) return reply;
  if (inspected.complete === false && inspected.state === 'needs-interaction' &&
    ['login-required', 'sso-required', 'sudo-required'].includes(inspected.reason)) {
    reply.reason = inspected.reason;
    reply.state = 'needs-interaction';
    reply.needs_interaction = true;
    return reply;
  }
  const sampled = Date.parse(inspected.observed_at);
  if (inspected.complete !== true || inspected.state !== 'inspected' || inspected.page !== targetPage ||
    !inspected.actor || inspected.actor.id !== request.actor.id || !login(inspected.actor.login) ||
    inspected.actor.login.toLowerCase() !== request.actor.login.toLowerCase() ||
    !Number.isFinite(sampled) || sampled < Date.parse(request.created_at) - 30000 || sampled > Date.parse(request.expires_at)) {
    return reply;
  }
  // A controls inventory cannot establish grant rows, role or repository IDs.
  reply.actor = { id: inspected.actor.id, login: inspected.actor.login };
  reply.reason = 'layout-unknown';
  return reply;
}

function inspectPackage(actor) {
  const home = process.env.HOME;
  if (process.platform !== 'darwin' || !home || !isAbsolute(home)) return null;
  let work;
  try {
    work = mkdtempSync(join(tmpdir(), 'fleet-package-inspection-'));
    const report = join(work, 'page.jsonl');
    const result = spawnSync('/bin/sh', [inspector, '--surface', 'package',
      '--actor-login', actor.login, '--actor-id', String(actor.id), '--out', report], {
      env: { HOME: home, PATH: '/usr/bin:/bin', LC_ALL: 'C', TMPDIR: work },
      stdio: 'ignore',
      timeout: 110000,
    });
    if (result.error || ![0, 1].includes(result.status)) return null;
    const info = lstatSync(report);
    if (!info.isFile() || info.size > maxWire) return null;
    const line = readFileSync(report, 'utf8').trim();
    if (!line || line.includes('\n')) return null;
    return JSON.parse(line);
  } catch {
    return null;
  } finally {
    if (work) rmSync(work, { recursive: true, force: true });
  }
}

async function run() {
  let size = 0;
  const chunks = [];
  for await (const chunk of process.stdin) {
    size += chunk.length;
    if (size > maxWire) throw new Error('invalid browser request size');
    chunks.push(chunk);
  }
  const request = readInspectionRequest(Buffer.concat(chunks, size));
  const reply = await observePackageInspection(request, inspectPackage);
  process.stdout.write(JSON.stringify(reply) + '\n');
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    await run();
  } catch {
    process.stderr.write('invalid Fleet package inspection request\n');
    process.exitCode = 2;
  }
}
