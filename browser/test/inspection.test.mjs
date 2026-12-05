import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
const source = readFileSync(new URL('../inspect-page.js', import.meta.url), 'utf8');
function fixture({ login='schmonz', actor='115089', duplicateActor=false, path='/orgs/Mavergreen/packages/container/mavericks-vm-images/settings' }={}) {
 const controls = [
  element('BUTTON', { id:'grant-access', 'aria-label':'Add repository' }, 'Add repository'),
  element('A', { href:'/Mavergreen/shipyard?token=must-not-escape' }, 'shipyard'),
  element('INPUT', { type:'hidden', name:'authenticity_token' }, 'must-not-escape'),
  element('INPUT', { type:'password', name:'credential' }, 'must-not-escape'),
  element('INPUT', { type:'checkbox', id:'repo-17', name:'repository_ids[]' }, ''),
 ];
 const main = { querySelectorAll(selector) { return selector.startsWith('h1') ? [element('H1', {}, 'Manage Actions access')] : controls; } };
 const document = { readyState:'complete', title:'Package settings', querySelectorAll(selector) {
  if (selector==='meta[name="user-login"]') return [{ content:login }];
  if (selector==='meta[name="octolytics-actor-id"]') {
   return duplicateActor ? [{ content:actor }, { content:'42' }] : [{ content:actor }];
  }
  return [];
 }, querySelector(selector) {
  if (selector==='main') { assert.equal(login,'schmonz','wrong actor must stop before reading page controls');return main; }
  return null;
 }};
 return { fleetExpectedActor:{id:115089,login:"schmonz"}, document, location:{ origin:'https://github.com', pathname:path, href:'https://github.com'+path }, URL, Date, Number };
}
function element(tagName, attrs, textContent) {
 return { tagName, textContent, checked:true, labels:[], options:[], getClientRects:()=>[{}], getAttribute(key) { assert.notEqual(key,'value','inspector must never read input values'); return attrs[key]??null; }, get value() { throw new Error('credential value read'); }, click() { throw new Error('inspection clicked a control'); } };
}
function inspect(context) { return JSON.parse(vm.runInNewContext(source,context)); }
test('inspection emits scoped metadata without credentials or secret query strings',()=>{
 const result=inspect(fixture());assert.equal(result.state,'inspected');assert.equal(result.actor.id,115089);
 const text=JSON.stringify(result);assert.ok(!text.includes('must-not-escape'));assert.ok(!text.includes('authenticity_token'));assert.ok(!text.includes('password'));
 assert.equal(result.controls.find(x=>x.tag==='a').href,'https://github.com/Mavergreen/shipyard');
 assert.equal(result.controls.find(x=>x.tag==='input').checked,true);
});
test('wrong actor and unrelated pages yield no control inventory',()=>{
 assert.equal(inspect(fixture({login:'another'})).state,'wrong-actor');
 assert.equal(inspect(fixture({path:'/settings/tokens'})).state,'wrong-page');
});
test('missing actor identity cannot produce a complete inspection',()=>{
 const result=inspect(fixture({actor:''}));assert.equal(result.complete,false);assert.equal(result.controls.length,0);
});

test('operator identity must be supplied rather than inferred from the page',()=>{
 const context=fixture();delete context.fleetExpectedActor;
 const result=inspect(context);assert.equal(result.complete,false);assert.equal(result.controls.length,0);
});

test('duplicate account metadata cannot attest the browser actor',()=>{
 const result=inspect(fixture({duplicateActor:true}));
 assert.equal(result.state,'actor-unavailable');
 assert.equal(result.controls.length,0);
 assert.equal(result.actor.id,0);
});
