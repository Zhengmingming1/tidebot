const fs = require('node:fs'), vm = require('node:vm'), assert = require('node:assert/strict');
const ctx = vm.createContext({console});
Object.assign(ctx,{state:{dict:{'cap.grant_err_session_busy':1,'cap.grant_err_discovery_changed':1,'cap.grant_err_not_installed':1}},rcGone404:e=>!!(e&&e.status===404&&e.data&&e.data.code==='not_found'),rcErrText:e=>'raw:'+e.message,T:k=>k, ic:()=>'', enc:encodeURIComponent, esc:s=>String(s).replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]))});
vm.runInContext(fs.readFileSync('src/capabilities.js','utf8'),ctx);
const empty=ctx.capGrantsHtml([]);
assert(empty.includes('cap.grant_purpose'));
assert(empty.includes('cap.grant_optional'));
assert(empty.includes('data-cap-open-extensions'));
assert.equal((empty.match(/<li>/g)||[]).length,3);
assert(!empty.includes('pill warn'));
const populated=ctx.capGrantsHtml([{component:'<bad>',capability_id:'cap_1',version_id:'v1',tools:[{name:'read"',description:'<script>bad</script>'},{name:'write'}],granted_tools:['read"']}]);
assert(!populated.includes('<script>'));
assert(populated.includes('&lt;bad&gt;'));
assert.equal((populated.match(/ checked/g)||[]).length,1);
assert(populated.includes('value="read&quot;"'));
assert(populated.includes('aria-describedby="cap-tool-description-0-0"'));
assert(populated.includes('id="cap-tool-description-0-0"'));
assert(populated.includes('cap.grant_no_description'));
assert(populated.includes('role="alert"'));
assert(!populated.includes('data-cap-open-extensions'));
console.log('PASS grant purpose, empty steps, scoped selection, escaping, accessible tool descriptions');
(async()=>{
 const events={}, inputs=[{value:'read',checked:true},{value:'write',checked:false}], buttons=[{},{}], error={textContent:''}, attrs={};
 const section={getAttribute:()=> '0',setAttribute:(k,v)=>attrs[k]=v,removeAttribute:k=>delete attrs[k]};
 const box={classList:{add(){}},setAttribute(){}};
 ctx.$=(s)=>s==='.modal'?box:s==='[data-cap-open-extensions]'?null:s==='[data-cap-grant-error]'?error:{addEventListener:(k,fn)=>events[s]=fn};
 ctx.$$=(s)=>s==='[data-cap-grant]'?[section]:s==='button,input'?[...buttons,...inputs]:inputs;
 ctx.modal=(html,mount)=>mount({},()=>{});ctx.toast=()=>{};
 const calls=[];let finish;
 ctx.api=(url,options)=>{if(options.method){calls.push(options);return new Promise(resolve=>finish=resolve);}return Promise.resolve([{component:'svc',capability_id:'cap',version_id:'v',discovery_hash:'hash',tools:[],granted_tools:[]}]);};
 await ctx.capGrantsDialog('session');events['[data-cap-grant-save]']();
 assert.equal(calls[0].method,'PUT');assert.deepEqual(JSON.parse(JSON.stringify(calls[0].body)),{session_id:'session',capability_id:'cap',version_id:'v',component:'svc',discovery_hash:'hash',tools:['read']});
 assert(inputs.every(x=>x.disabled));assert.equal(attrs['aria-busy'],'true');
 events['[data-cap-grant-save]']();assert.equal(calls.length,1);
 finish({});await new Promise(setImmediate);assert(inputs.every(x=>!x.disabled));
 events['[data-cap-grant-revoke]']();assert.equal(calls[1].method,'DELETE');assert.equal(calls[1].body.tools.length,0);
 finish({});await new Promise(setImmediate);assert(inputs.every(x=>!x.checked));assert.equal(attrs['aria-busy'],undefined);
 console.log('PASS exact scoped grant/revoke payloads, busy lock, duplicate-click prevention, restoration');
 // Answers that say the dialog is out of date: one harness that records opened
 // dialogs, closes, the page's onGone and toasts.
 const fail=(status,code)=>{const e=new Error('server text');e.status=status;e.data={code};return e;};
 const opened=[], toasts=[];let gone=0, answer=null, list=null;
 const mk=()=>{const ev={},err={textContent:'',scrollIntoView(o){this.scrolled=o.block;}},ins=[{value:'read',checked:true}],btns=[{},{}];
  const sec={getAttribute:()=> '0',setAttribute(){},removeAttribute(){}};
  return {ev,err,ins,btns,sec,closed:0};};
 ctx.modal=(html,mount)=>{const d=mk();opened.push(d);
  ctx.$=(s,r)=>s==='.modal'?box:s==='[data-cap-open-extensions]'?null:s==='[data-cap-grant-error]'?d.err:{addEventListener:(k,fn)=>d.ev[s]=fn};
  ctx.$$=(s)=>s==='[data-cap-grant]'?(list||[]).map(()=>d.sec):s==='button,input'?[...d.btns,...d.ins]:d.ins;
  mount({},()=>{d.closed++;});};
 ctx.toast=(m,bad)=>toasts.push([m,!!bad]);
 ctx.api=(url,o)=>{if(o&&o.method)return Promise.reject(answer);return Promise.resolve(list);};
 const one=[{component:'svc',capability_id:'cap',version_id:'v',discovery_hash:'h',tools:[],granted_tools:[]}];
 const run=async(a,l)=>{opened.length=0;toasts.length=0;gone=0;answer=a;list=l||one;
  await ctx.capGrantsDialog('session',()=>gone++);opened[0].ev['[data-cap-grant-save]']();for(let i=0;i<4;i++)await new Promise(setImmediate);};
 // deleted elsewhere: the dialog closes, the page is told once, no error line or toast
 await run(fail(404,'not_found'));
 assert.equal(opened[0].closed,1);assert.equal(gone,1);assert.equal(opened[0].err.textContent,'');assert.equal(toasts.length,0);
 assert.equal(opened.length,1);assert(opened[0].ins.every(x=>x.disabled),'closed dialog is not re-enabled');
 // a 404 without the code (route unavailable) is an ordinary error
 await run(fail(404,undefined));
 assert.equal(gone,0);assert.equal(opened[0].closed,0);assert.equal(opened[0].err.textContent,'raw:server text');
 // busy: stays open, translated reason on the row, controls usable again
 await run(fail(409,'session_busy'));
 assert.equal(opened.length,1);assert.equal(opened[0].err.textContent,'cap.grant_err_session_busy');assert(opened[0].ins.every(x=>!x.disabled));
 // tools changed since the dialog was drawn: reopened with the current list, reason on that row
 await run(fail(409,'discovery_changed'));
 assert.equal(opened.length,2);assert.equal(opened[0].closed,1);assert.equal(opened[1].err.textContent,'cap.grant_err_discovery_changed');assert.equal(opened[1].err.scrolled,'center','reason scrolled out from behind the footer');assert.equal(toasts.length,0);
 // the extension's row is gone after reloading (uninstalled): the reason is a toast instead
 opened.length=0;toasts.length=0;answer=fail(409,'not_installed');list=one;
 await ctx.capGrantsDialog('session',()=>gone++);list=[];opened[0].ev['[data-cap-grant-save]']();for(let i=0;i<4;i++)await new Promise(setImmediate);
 assert.equal(opened.length,2);assert.deepEqual(toasts,[['cap.grant_err_not_installed',false]]);
 // a sign-in prompt is left to the API layer: no error line, controls back
 await run(Object.assign(new Error('auth'),{auth:true}));
 assert.equal(opened[0].err.textContent,'');assert(opened[0].ins.every(x=>!x.disabled));assert.equal(gone,0);
 console.log('PASS deleted session closes and tells the page, stale review reopens with reason, busy translated');
})().catch(e=>{console.error(e);process.exitCode=1;});
