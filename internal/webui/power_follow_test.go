package webui

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestPowerCardFollows: Settings › General › Power used to show the waiting list
// it had when the page opened; a held run released on mains power stayed listed
// until you left and came back. Under node with the real livePoll / revGate /
// liveFollow / liveQuiet: power.get is asked again only when /api/rev moves, the
// card is repainted only when the answer differs, held while the mode picker has
// the focus, and the poll stops when you leave the page or the card is gone. A
// slow first answer after you moved on starts no poll.
func TestPowerCardFollows(t *testing.T) {
	src := liveSrc(t)
	grab := func(re string) string {
		s := regexp.MustCompile(re).FindString(src)
		if s == "" {
			t.Fatalf("not found: %s", re)
		}
		return s
	}
	helpers := grab(`(?s)  var poller = \{.*?\n  function stopPoll\(\) \{[^\n]*\n`) +
		grab(`(?s)  function revGate\(\) \{.*?\n  \}\n`) +
		grab(`(?s)  function liveEvery\(busy\) \{[^\n]*\n`) +
		grab(`(?s)  function liveQuiet\(box\) \{.*?\n  \}\n`) +
		grab(`(?s)  function liveFollow\(load, shown, apply, quiet\) \{.*?\n  \}\n`) +
		grab(`(?s)  function powerFollow\(card, v\) \{.*?\n  \}\n`) +
		grab(`(?s)  function powerWire\(\) \{.*?\n  \}\n`)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
var timers=[], now=0;
function setTimeout(fn, ms){ timers.push({fn:fn, at:now+ms}); return timers.length; }
function clearTimeout(id){ if(id && timers[id-1]) timers[id-1].fn=null; }
Date.now=function(){ return now; };
async function advance(ms){ var end=now+ms; for(;;){ var due=timers.map(function(x,i){return [x,i];}).filter(function(p){ return p[0].fn && p[0].at<=end; }).sort(function(a,b){ return a[0].at-b[0].at; })[0]; if(!due) break; now=due[0].at; var f=due[0].fn; due[0].fn=null; f(); for(var k=0;k<10;k++) await Promise.resolve(); await new Promise(function(r){ setImmediate(r); }); } now=end; }
function El(tag,id){ this.tagName=tag; this.id=id; this.kids=[]; this.parent=null; this.innerHTML=""; this.textContent=""; this.disabled=false; this.isContentEditable=false; this.listeners={}; }
El.prototype.add=function(k){ k.parent=this; this.kids.push(k); return k; };
El.prototype.contains=function(n){ for(var x=n;x;x=x.parent) if(x===this) return true; return false; };
El.prototype.addEventListener=function(e,f){ this.listeners[e]=f; };
var root=new El("BODY"), modalRoot=root.add(new El("DIV","modal-root"));
var card, sel, els;
function build(){ card=root.add(new El("SECTION","set-power")); sel=card.add(new El("SELECT","pwr-mode")); els={"#set-power":card,"#pwr-mode":sel,"#pwr-now":card.add(new El("SPAN")),"#pwr-sub":card.add(new El("SMALL")),"#pwr-wait":card.add(new El("DIV"))}; }
build();
var document={ activeElement:root, hidden:false, contains:function(n){ return root.contains(n); } };
var window={ getSelection:function(){ return null; } };
var location={ hash:"#/settings" };
function $(q){ if(q==="#modal-root") return modalRoot; if(q==="#drawer"||q===".popover[role=menu]"||q===".editing") return null; return els[q]||null; }
var state={ lastInput:0 }, net={ down:false }, evs={ st:{ rev:"1.0" } }, live=true;
function evsLive(){ return live; }
var revAsks=0, serverRev="1.0";
var view={ mode:"low", state:{known:true,has_battery:true,on_battery:true,percent:40}, waiting:2, waiting_tasks:[{id:"a",name:"A"},{id:"b",name:"B"}] };
var gets=0, firstGet=null;
function clone(x){ return JSON.parse(JSON.stringify(x)); }
function apiRaw(path, opts){
  if(path==="/api/rev"){ revAsks++; return Promise.resolve({rev:serverRev}); }
  if(path==="/api/rpc/power.get"){ gets++; if(!opts||opts.method!=="POST") throw new Error("power.get must be POST"); return Promise.resolve({result:clone(view)}); }
  throw new Error("unexpected "+path);
}
var cache={};
function rpcKey(m,p){ return "rpc:"+m+":"+JSON.stringify(p||{}); }
function swrPut(k,d){ cache[k]=JSON.stringify(d); return false; }
function rpc(m){ if(m!=="power.get") throw new Error(m); gets++; return firstGet ? firstGet : Promise.resolve(clone(view)); }
var painted=[];
function powerPaint(v){ painted.push(v.waiting); }
function fail(e){ throw e; }
function savedMark(){}
` + helpers + `
var bad=[];
(async function(){
  powerWire(); await advance(0);
  if(painted.join()!=="2"||gets!==1) bad.push("first paint: "+painted+" gets "+gets);
  await advance(10000);
  if(gets!==2||painted.length!==1) bad.push("first rev check reloads once, same data no repaint: gets "+gets+" painted "+painted);
  await advance(10000);
  if(gets!==2) bad.push("unchanged rev asked power.get: "+gets);
  // the held run is released on mains power: settings write → rev moves
  view.waiting=0; view.waiting_tasks=[]; view.state.on_battery=false; evs.st.rev="1.1";
  await advance(2000);
  if(painted.join()!=="2,0") bad.push("released hold not repainted within 2 s: "+painted);
  if(cache["rpc:power.get:{}"]!==JSON.stringify(view)) bad.push("page cache not refreshed");
  // you are choosing a mode: the new answer waits until the picker loses focus
  view.waiting=1; view.waiting_tasks=[{id:"c",name:"C"}]; evs.st.rev="1.2"; document.activeElement=sel;
  await advance(4000);
  if(painted.length!==2) bad.push("repainted under the focused picker: "+painted);
  var g=gets; document.activeElement=root; await advance(2000);
  if(painted.join()!=="2,0,1"||gets!==g) bad.push("held answer not painted once quiet (or refetched): "+painted+" gets "+gets+"/"+g);
  // without the change stream: /api/rev every 5 s while you use the page, 15 s when idle
  live=false; state.lastInput=now; var r0=revAsks; await advance(10000);
  if(revAsks-r0!==2) bad.push("active page should ask rev every 5 s: "+(revAsks-r0));
  state.lastInput=now-200000; r0=revAsks; await advance(30000);
  if(revAsks-r0!==2) bad.push("idle page should ask rev every 15 s: "+(revAsks-r0));
  // leaving Settings stops the poll
  live=true; location.hash="#/tasks"; g=gets; evs.st.rev="2.0"; await advance(10000);
  if(gets!==g||poller.fn) bad.push("poll kept going after leaving: gets "+(gets-g));
  // the card is replaced (page re-rendered): the old poll stops
  location.hash="#/settings"; powerWire(); await advance(0); var oldCard=card; root.kids.splice(root.kids.indexOf(oldCard),1); oldCard.parent=null; g=gets; evs.st.rev="2.1"; await advance(4000);
  if(gets!==g||poller.fn) bad.push("detached card still polled: "+(gets-g)+" "+!!poller.fn);
  // a slow first answer that lands after you moved on starts no poll
  build(); var release; firstGet=new Promise(function(r){ release=r; });
  var other=function(){}; powerWire(); location.hash="#/runs"; poller.fn=other; release(clone(view)); await advance(0);
  if(poller.fn!==other) bad.push("late answer took over the next page's poller");
  if(bad.length){ console.error(bad.join("\n")); process.exitCode=1; } else console.log("ok");
})();
`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("power follow: %v\n%s", err, out)
	}
}
