// Binding / dependency-preference dialogs show the server's code in the page's
// language, not the raw English message (before: every one was a 500).
const fs = require('node:fs'), vm = require('node:vm'), assert = require('node:assert/strict');
const ctx = vm.createContext({console});
const dict = {'cap.err_invalid_owner':1,'cap.err_binding_limit':1,'cap.err_not_installed':1,'cap.err_invalid_path':1,'cap.err_invalid_tool':1,'cap.err_preference_limit':1};
Object.assign(ctx,{state:{dict},rcErrText:e=>'raw:'+e.message,T:k=>'T:'+k,ic:()=>'',enc:encodeURIComponent,capText:k=>k,
  esc:s=>String(s).replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]))});
vm.runInContext(fs.readFileSync('src/capabilities.js','utf8'),ctx);
const fail=(status,code,msg)=>{const e=new Error(msg||'server text');e.status=status;e.data=code?{code}:{};return e;};
assert.equal(ctx.capErrText(fail(400,'binding_limit')),'T:cap.err_binding_limit');
assert.equal(ctx.capErrText(fail(409,'not_installed')),'T:cap.err_not_installed');
assert.equal(ctx.capErrText(fail(500,undefined,'disk full')),'raw:disk full');
assert.equal(ctx.capErrText(fail(400,'no_such_code')),'raw:server text');
const auth=new Error('sign in');auth.auth=true;assert.equal(ctx.capErrText(auth),'');
console.log('PASS capErrText: known codes translated, others fall back, sign-in left to login');
const tick=async()=>{for(let i=0;i<4;i++)await new Promise(setImmediate);};
(async()=>{
 // bindings dialog: PUT and DELETE failures
 let answer=null;const ev={},err={textContent:''},sel={value:'0'},rowBtn={getAttribute:()=>'0',addEventListener:(k,fn)=>ev.unbind=fn,closest:()=>({remove(){}})};
 ctx.$=(s)=>s==='#cap-bind-error'?err:s==='#cap-bind-target'?sel:{addEventListener:(k,fn)=>ev[s]=fn};
 ctx.$$=(s)=>s==='[data-cap-unbind]'?[rowBtn]:[];
 ctx.modal=(html,mount)=>mount({},()=>{});ctx.toast=()=>{};
 ctx.api=(url,o)=>{if(o&&o.method)return Promise.reject(answer);
   return Promise.resolve(url.includes('targets')?[{kind:'task',id:'t1',name:'T1'}]:[{owner_kind:'task',owner_id:'t1',capability_id:'c'}]);};
 await ctx.capBindingsDialog('c');
 const b={disabled:false};answer=fail(400,'invalid_owner','binding owner does not exist');
 ev['#cap-bind-save']({currentTarget:b});await tick();
 assert.equal(err.textContent,'T:cap.err_invalid_owner');assert.equal(b.disabled,false);
 answer=fail(409,'not_installed');ev.unbind();await tick();
 assert.equal(err.textContent,'T:cap.err_not_installed');assert.equal(rowBtn.disabled,false);
 console.log('PASS bindings dialog: bind / unbind failures in the page language, button usable again');
 // dependency preferences dialog: PUT failure
 const pev={},perr={textContent:''},pb={disabled:false};
 const form={elements:{name:{value:'dws'},path:{value:'bin/dws'},prefer_managed:{checked:false}}};
 ctx.$=(s,r)=>s==='[data-preference-error]'?perr:s==='button'?pb:{addEventListener:(k,fn)=>pev[s]=fn};
 ctx.$$=()=>[];
 ctx.api=(url,o)=>o&&o.method?Promise.reject(answer):Promise.resolve({preferences:[]});
 await ctx.capDependencyPreferences();
 answer=fail(400,'invalid_path','configured executable path must be absolute');
 pev['#cap-preference-form']({preventDefault(){},currentTarget:form});await tick();
 assert.equal(perr.textContent,'T:cap.err_invalid_path');assert.equal(pb.disabled,false);
 console.log('PASS dependency preferences: invalid path explained in the page language');
})().catch(e=>{console.error(e);process.exit(1);});
