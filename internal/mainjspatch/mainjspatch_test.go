package mainjspatch

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestPatchNoGoogleSignInV239AndV240(t *testing.T) {
	v239 := `
function jvb(a,b){a._authActor.send({type:"AUTH_SUCCESS",data:b});}
const x=c.hasToken?"yes":"no";
q!=="signedOut"&&q!=="validatingLogin"&&q!=="loginError"&&Lyb(a,{trigger:"validate_no_token"},!1);
r&&t?jvb(a,t):(a.startupAuth.fallback=r?"transient_fallback":"error_fallback",a._authActor.send({type:"SIGN_OUT"}));
(h=h==="uninitialized"&&k!=="licenseRequired"&&k!=="projectRequired"?a._authActor.send({type:"SIGN_OUT"}):p(await q(r(a,{trigger:"validate_invalid",failureCase:k},c,d?{callOptions:d,projectId:c.projectId,location:c.location}:void 0))));
`
	out239, cnt239 := PatchNoGoogleSignIn(v239)
	if cnt239 != 3 {
		t.Fatalf("expected 3 replacements for v2.39.0, got %d\n%s", cnt239, out239)
	}
	if strings.Contains(out239, `type:"SIGN_OUT"`) {
		t.Fatalf("expected all SIGN_OUT sends bypassed in v2.39.0, got:\n%s", out239)
	}
	if !strings.Contains(out239, `jvb(a,c||{isGcpTos:!1,projectId:"",location:""})`) {
		t.Fatalf("expected jvb bypass call in v2.39.0, got:\n%s", out239)
	}

	v240 := `
function nyb(a,b){a.sessionGeneration=Yxb(b.sessionGeneration);a._authActor.send({type:"AUTH_SUCCESS",data:b});}
const x=m.hasToken?"yes":"no";
q!=="signedOut"&&q!=="validatingLogin"&&q!=="loginError"&&Lyb(a,{trigger:"validate_no_token"},!1);
!a.disableOfflineSessionRestore&&r&&t?nyb(a,t):(a.startupAuth.fallback=r?"transient_fallback":"error_fallback",a._authActor.send({type:"SIGN_OUT"}));
((h=h==="uninitialized")&&k!=="licenseRequired"&&k!=="projectRequired"?a._authActor.send({type:"SIGN_OUT"}):p(await q(r(a,{trigger:"validate_invalid",failureCase:k},m,d?{callOptions:d,projectId:m.projectId,location:m.location}:void 0))));
`
	out240, cnt240 := PatchNoGoogleSignIn(v240)
	if cnt240 != 3 {
		t.Fatalf("expected 3 replacements for v2.40.0, got %d\n%s", cnt240, out240)
	}
	if strings.Contains(out240, `type:"SIGN_OUT"`) {
		t.Fatalf("expected all SIGN_OUT sends bypassed in v2.40.0, got:\n%s", out240)
	}
	if !strings.Contains(out240, `nyb(a,m||{isGcpTos:!1,projectId:"",location:""})`) {
		t.Fatalf("expected nyb bypass call in v2.40.0, got:\n%s", out240)
	}
	if !strings.Contains(out240, `!a.disableOfflineSessionRestore&&r&&t?nyb(a,t):(a.startupAuth.fallback=r?"transient_fallback":"error_fallback",nyb(a,t||m||{isGcpTos:!1,projectId:"",location:""}))`) {
		t.Fatalf("expected v2.40.0 catchRe2 bypass preserving disableOfflineSessionRestore, got:\n%s", out240)
	}

	// Verify kvbRe also handles unparenthesized outer form `(h=h==="uninitialized")&&k!=="licenseRequired"...`
	v240NoOuter := strings.Replace(v240, `((h=h==="uninitialized")`, `(h=h==="uninitialized")`, 1)
	out240NoOuter, cntNoOuter := PatchNoGoogleSignIn(v240NoOuter)
	if cntNoOuter != 3 || strings.Contains(out240NoOuter, `type:"SIGN_OUT"`) {
		t.Fatalf("expected 3 replacements without outer paren, got cnt=%d\n%s", cntNoOuter, out240NoOuter)
	}

	// Idempotent on second run and no-op when AUTH_SUCCESS missing.
	if outAgain, cntAgain := PatchNoGoogleSignIn(out240); cntAgain != 0 || outAgain != out240 {
		t.Fatalf("expected idempotent PatchNoGoogleSignIn, got cnt=%d", cntAgain)
	}
	if outNoop, cntNoop := PatchNoGoogleSignIn(`console.log("noop")`); cntNoop != 0 || outNoop != `console.log("noop")` {
		t.Fatalf("expected no-op when anchor missing, got cnt=%d", cntNoop)
	}
}

func TestPatchServerWebviewBrowser(t *testing.T) {
	raw := `function EQb(){return DQb}var FQb=["builtinBrowserHost","electronNative","electronAPI"];function GQb(){if(typeof window!=="undefined"){if(DQb)return DQb;}}function HQb(){return Bc(N.CascadeToolConfigSchema,{antigravityBrowser:g===!1?Bc(N.AntigravityBrowserToolConfigSchema,{enableBrowserSubagentWebview:!1}):void 0})}var hvc=a=>{var b=kR(bJ());return b?I.createElement(b.content,{...a,browserPane:b}):null};var Xgf={browserAuxPane:{feature:!1,applyAll:[...(a.electronWebviewBrowser&&D?[{runtimeGating:{host:[ej.Electron],customFlag:"enable-hub-builtin-browser"},feature:a.electronWebviewBrowser}]:[])]}}`
	out, cnt := PatchServerWebviewBrowser(raw)
	if cnt != 4 {
		t.Fatalf("expected 4 matches (HQb + EQb/GQb + bap + hvc), got %d (%s)", cnt, out)
	}
	for _, want := range []string{
		`antigravityBrowser:(g===!1&&!globalThis.__AGY_WCV_BRIDGE_READY__)?Bc(N.AntigravityBrowserToolConfigSchema,{enableBrowserSubagentWebview:!1}):void 0`,
		`globalThis.__AGY_LOCAL_HUB_WINDOW_ID__=DQb;return DQb}`,
		`if(globalThis.__AGY_WCV_BRIDGE_READY__&&globalThis.__AGY_HUB_WINDOW_ID__)return globalThis.__AGY_HUB_WINDOW_ID__;`,
		`globalThis.__AGY_WCV_BRIDGE_READY__&&a.electronWebviewBrowser?[{runtimeGating:{host:[ej.Web.Desktop,ej.Web.Mobile]},feature:{...a.electronWebviewBrowser,engine:"extension",showInOverviewPanel:!0,content:__agyServerBrowserPane}}]:[]`,
		`function __agyServerBrowserPane(p){var r=(0,I.useRef)(null);`,
		`globalThis.__AGY_MOUNT_SERVER_BROWSER_PANE__`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in patched output: %s", want, out)
		}
	}
	if out2, cnt2 := PatchServerWebviewBrowser(out); cnt2 != 0 || out2 != out {
		t.Fatalf("expected idempotent PatchServerWebviewBrowser, got cnt=%d", cnt2)
	}

	// Full native Desktop toolbar + Shared Partition (kS) + Downloads (XAc) + Side Panel auto-open (YUd) + Browser Actuator fixture.
	full := raw + `;` +
		`function kS(a){return(a=a?.trim().toLowerCase())?` + "`persist:hub-browser-${UHa(a).toString(16).padStart(8,\"0\")}`" + `:"persist:hub-browser-anonymous"}` +
		`function QUd(a){if(!a)return[];var b=new Set,c=PUd(a);C2(c)||(a=RV(a,c),C2(a)||b.add(a));return Array.from(b).sort()}` +
		`function MUd(a){var c=new MTd();c.register(a.client);return{reportTakeover:(d,f)=>{c.onUserTakeoverChanged(d,f)},readvertise:()=>{c.readvertise()}}}` +
		`function XAc(){var a=wk().get("electronNativeFeature"),b=a?.onWebviewDownloadProgress;return b?a:null}` +
		`function YUd(){var a=wk(),b=(0,I.useContext)(dA),c=b?.subscribeToAgentBrowserRequests;var x=Jl();var la={openOrSelectTab:({conversationId:ca,tabId:na,url:Ba,title:ra,background:ea,agentOwned:ia})=>{var oa=x.getState();ca=RV(oa,ca);WU(x.dispatch,{panelScope:ca,tabId:na,keepOpen:!0,background:!ia,deferActivation:!ia,content:{type:"customView",customView:{customPaneKey:"browser",serializedInputs:Ba}}});ia&&(x.dispatch(Gs({panelScope:ca,isOpen:!0,dismissTransientCollapse:!1})),x.dispatch(ts({panelScope:ca,tabId:na})))},stopAgentBrowser:(ca,na,Ba)=>{return ca}};var ua=(a=Dpc())?new KUd(a):void 0;M.current=ua;a=new avc({pool:rS(),paneHost:la,isScriptExecutionEnabled:()=>!0});return la}` +
		`function Hvc({className:a,testId:b,children:c}){var d=Gvc(),f=pU(d?"v50":null,["impression"]);return I.createElement("div",null,c)}` +
		`var YAc=({currentUrl:a,securityState:b,reserveLeadingSlot:c,loading:d,canGoBack:f,canGoForward:g})=>null;` +
		`function Lyc({loading:a}){var [b,c]=(0,I.useState)(a),[d,f]=(0,I.useState)(a?"loading":"idle");return null}` +
		`function Vwc(a,b){var c=Ll(QB);a=a??kS(c?.email);var d=awc(a,b),f=Od()?.core.storageService;return{entries:[]}}` +
		`function bBc(a){try{{let g=Lj().experiments["max-media-attachments"];return null}}catch{return null}}` +
		`async function cBc({dataUrl:a,sourceMimeType:b,initialInputBox:c,maxMedia:d,getActiveInputBox:f}){return}` +
		`function C9b(){var {getLexicalEditor:a,isNested:b}=(0,I.useContext)(oM),{getActiveEditor:c,isNoop:d}=(0,I.useContext)(lP);return{addTextToChat:()=>!0,isNoop:d}}`
	outFull, cntFull := PatchServerWebviewBrowser(full)
	if cntFull != 10 {
		t.Fatalf("expected 10 matches on full fixture (HQb + EQb/GQb + QUd + XAc + kS + YUd + stopAgent + MUd + bap + hvc/YAc), got %d", cntFull)
	}
	for _, want := range []string{
		`__AGY_REMOTE_CONVOS__`,
		`__AGY_ACTUATOR_READVERTISE__`,
		`__AGY_SERVER_DOWNLOADS_API__`,
		`__AGY_AUTO_OPEN_BROWSER_PANE__`,
		`__AGY_UPDATE_BROWSER_TAB_META__`,
		`__AGY_GET_ACTIVE_CONVO_ID__`,
		`__AGY_STOP_AGENT_BROWSER__`,
		`persist:hub-browser-shared`,
		`captureFullScreenshot`,
		`onClearSiteData:`,
		`I.createElement(Hvc,{className:"flex flex-col h-full w-full",testId:"builtin-browser-pane"}`,
		`I.createElement(YAc,{securityState:sec,currentUrl:st.url`,
		`I.createElement(Lyc,{loading:st.loading})`,
		`onCaptureScreenshot:`,
		`onToggleInspectMode:`,
		`onPickElement:`,
		`bBc(inCtx.getActiveInputBox)`,
		`cBc({dataUrl:du`,
		`Vwc()`,
		`C9b()`,
	} {
		if !strings.Contains(outFull, want) {
			t.Fatalf("missing native toolbar/actuator token %q in patched output", want)
		}
	}
	if outFull2, cntFull2 := PatchServerWebviewBrowser(outFull); cntFull2 != 0 || outFull2 != outFull {
		t.Fatalf("expected idempotent full PatchServerWebviewBrowser, got cnt=%d", cntFull2)
	}
	if _, err := exec.LookPath("node"); err == nil {
		// Verify patched JS parses cleanly and QUd + MUd readvertise registers remote conversations at runtime.
		cmd := exec.Command("node", "-e", `
const vm = require('vm');
const src = process.argv[1];
let readvertised = 0;
const ctx = {
  globalThis: {},
  PUd: () => undefined,
  C2: (x) => !x,
  RV: (_a, x) => x,
  MTd: class { register() {} readvertise() { readvertised++; } },
  a: {}, D: false, ej: { Electron: 1, Web: { Desktop: 2, Mobile: 3 } },
  I: { createElement: () => null, useRef: () => ({}), useState: (x) => [x, () => {}], useEffect: () => {}, useContext: () => ({}) },
  kR: () => null, bJ: () => null,
};
ctx.globalThis = ctx;
ctx.__AGY_SHARED_BROWSER_SESSION__ = true;
ctx.UHa = () => 1;
vm.runInNewContext(src, ctx);
if (ctx.kS('user1@example.com') !== 'persist:hub-browser-shared' || ctx.kS('user2@example.com') !== 'persist:hub-browser-shared') {
  throw new Error('expected unified shared partition across accounts');
}
ctx.MUd({ client: {} });
if (typeof ctx.__AGY_ACTUATOR_READVERTISE__ !== 'function') throw new Error('missing readvertise hook');
ctx.__AGY_ACTUATOR_READVERTISE__('convo-remote-99');
const ids = ctx.QUd({});
if (!ids.includes('convo-remote-99') || readvertised !== 1) throw new Error('unexpected state: ' + JSON.stringify({ ids, readvertised }));
console.log('OK');
`, outFull)
		if res, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(res), "OK") {
			t.Fatalf("node runtime check of patched server browser failed: err=%v out=%s", err, string(res))
		}
	}
}

func TestPatchDefaultNoProjectLegacyAndV240(t *testing.T) {
	legacy := `const kdr=(a,b,c,d,e,f)=>{if(b)return b;if(d&&f)return fn(a);if(c){let y=e.find(z=>z.conversationIds.includes(a));return y}};`
	outLeg, cntLeg := PatchDefaultNoProject(legacy)
	if cntLeg != 1 {
		t.Fatalf("expected 1 replacement for legacy arrow kdr, got %d\n%s", cntLeg, outLeg)
	}
	if !strings.Contains(outLeg, `if((e&&f)||(d&&f))return fn(a)`) {
		t.Fatalf("unexpected legacy kdr patch: %s", outLeg)
	}

	v240 := `function kdr(a,b,{enableStandaloneConversations:c,strictWorkspaceRouting:d,isWorkspaceEmpty:f,conversationLocations:g},h){return b?b:d&&f?"outside-of-project":(x=Udr(x,g,h))?x:c?"outside-of-project":void 0}`
	out240, cnt240 := PatchDefaultNoProject(v240)
	if cnt240 != 1 {
		t.Fatalf("expected 1 replacement for v2.40.0 kdr, got %d\n%s", cnt240, out240)
	}
	if !strings.Contains(out240, `return b?b:(c&&f)||(d&&f)?"outside-of-project":`) {
		t.Fatalf("unexpected v2.40.0 kdr patch: %s", out240)
	}
	if outAgain, cntAgain := PatchDefaultNoProject(out240); cntAgain != 0 || outAgain != out240 {
		t.Fatalf("expected idempotent v2.40.0 PatchDefaultNoProject, got cnt=%d", cntAgain)
	}

	if _, err := exec.LookPath("node"); err != nil {
		return
	}
	patchedJSON, _ := json.Marshal(out240)
	driver := `
const vm = require('vm');
const ctx = { x: null, Udr: () => 'last-ws-id' };
vm.runInNewContext(` + string(patchedJSON) + `, ctx);
const r1 = ctx.kdr({}, undefined, { enableStandaloneConversations: true, strictWorkspaceRouting: false, isWorkspaceEmpty: true, conversationLocations: [] }, {});
if (r1 !== 'outside-of-project') { console.error('FAIL r1:', r1); process.exit(1); }
const r2 = ctx.kdr({}, 'explicit-proj', { enableStandaloneConversations: true, strictWorkspaceRouting: false, isWorkspaceEmpty: true, conversationLocations: [] }, {});
if (r2 !== 'explicit-proj') { console.error('FAIL r2:', r2); process.exit(2); }
const r3 = ctx.kdr({}, undefined, { enableStandaloneConversations: true, strictWorkspaceRouting: false, isWorkspaceEmpty: false, conversationLocations: [] }, {});
if (r3 !== 'last-ws-id') { console.error('FAIL r3:', r3); process.exit(3); }
console.log('OK');
`
	out, err := exec.Command("node", "-e", driver).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("v2.40.0 kdr VM execution failed: err=%v out=%s", err, string(out))
	}
}

func TestPatchUserStatusDraftSafeAndImmerVM(t *testing.T) {
	v241 := `var vA=Symbol("USER_STATUS_LOADED"),FA=Symbol("PENDING_PLAN_CHANGE_NUX");function Jdb(a,b){return Object.assign(Ac(I.UserStatusSchema,a),{[vA]:b.loaded,[FA]:b.pendingPlanChangeNux})}`
	patched, cnt := PatchUserStatusDraftSafe(v241)
	if cnt != 1 {
		t.Fatalf("expected 1 replacement for PatchUserStatusDraftSafe, got %d\n%s", cnt, patched)
	}
	if outAgain, cntAgain := PatchUserStatusDraftSafe(patched); cntAgain != 0 || outAgain != patched {
		t.Fatalf("expected idempotent PatchUserStatusDraftSafe, got cnt=%d", cntAgain)
	}
	if _, err := exec.LookPath("node"); err != nil {
		return
	}
	patchedJSON, _ := json.Marshal(patched)
	driver := `
const vm = require('vm');
const revokes = [];
function wrapDraft(obj) {
  const { proxy, revoke } = Proxy.revocable(obj, { get(t, k) { return t[k]; } });
  revokes.push(revoke);
  return proxy;
}
const ctx = { I: { UserStatusSchema: {} }, Ac: (_s, a) => ({ ...a }) };
vm.runInNewContext(` + string(patchedJSON) + `, ctx);
const nuxDraft = wrapDraft({ tierId: 'g1-pro-tier', planName: 'Google AI Pro' });
const next = ctx.Jdb({}, { loaded: true, pendingPlanChangeNux: nuxDraft });
revokes.forEach((fn) => fn());
const got = next[ctx.FA];
if (!got || got.tierId !== 'g1-pro-tier' || got.planName !== 'Google AI Pro') {
  console.error('FAIL:', got);
  process.exit(1);
}
console.log('OK');
`
	out, err := exec.Command("node", "-e", driver).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("v2.41 Jdb VM execution failed: err=%v out=%s", err, string(out))
	}
}

func TestPatchDefaultNoProjectV242Handlers(t *testing.T) {
	v242 := strings.Join([]string{
		`function lLc(){return({goToNewConversation:a,turnOnMagicWorkspace:b,projectId:c,newConversationDefault:d})=>{d==="noProject"?a("outside-of-project"):d==="lastWorkspace"&&c&&c!=="outside-of-project"?a(c):(a(c),b())}}`,
		`var iMc=({goToNewConversation:a,projectId:b,newConversationDefault:c})=>{a(c==="lastWorkspace"&&b?b:"outside-of-project")},nMc=({goToNewConversation:a,projectId:b})=>{a(b)},oMc=null;`,
		`projectsCustomizations:{feature:{openNewConversation:({goToNewConversation:V,` + "\n" + `projectId:Y})=>{V(Y)},magicWorkspaceEnabled:!1}}`,
		`applyFirst:[{runtimeGating:{userCohort:["google"]},feature:{openNewConversation:({goToNewConversation:c,projectId:d})=>{c(d)}}}]`,
	}, "\n")

	patched, cnt := PatchDefaultNoProject(v242)
	if cnt != 5 {
		t.Fatalf("expected 5 replacements for v2.42.0 openNewConversation handlers, got %d\n%s", cnt, patched)
	}
	if strings.Contains(patched, `=>{V(Y)}`) || strings.Contains(patched, `=>{c(d)}`) || strings.Contains(patched, `=>{a(b)}`) {
		t.Fatalf("unpatched projectId pass-through remained:\n%s", patched)
	}
	if strings.Contains(patched, `c==="lastWorkspace"`) || strings.Contains(patched, `d==="lastWorkspace"`) {
		t.Fatalf("unpatched lastWorkspace fallback remained:\n%s", patched)
	}
	if again, cntAgain := PatchDefaultNoProject(patched); cntAgain != 0 || again != patched {
		t.Fatalf("expected idempotent v2.42.0 PatchDefaultNoProject, got cnt=%d", cntAgain)
	}

	if _, err := exec.LookPath("node"); err != nil {
		return
	}
	snippet := `
const vm = require('vm');
const calls = [];
const go = (p) => calls.push(p);
const turnOn = () => calls.push('MAGIC');
const src = ` + func() string { b, _ := json.Marshal(patched); return string(b) }() + `;
const parts = src.split('\n');
const ctx = { calls, go, turnOn, lLc: null, iMc: null, nMc: null };
vm.runInNewContext(parts[0] + '\n' + parts[1], ctx);
ctx.lLc()({ goToNewConversation: go, turnOnMagicWorkspace: turnOn, projectId: 'proj-1', newConversationDefault: 'lastWorkspace' });
ctx.iMc({ goToNewConversation: go, projectId: 'proj-1', newConversationDefault: 'lastWorkspace' });
ctx.nMc({ goToNewConversation: go, projectId: 'proj-1' });
const appLine = parts[2] + '\n' + parts[3];
const appHandler = vm.runInNewContext('({' + appLine.slice(appLine.indexOf('openNewConversation:'), -1) + ').openNewConversation', ctx);
const googleHandler = vm.runInNewContext('({' + parts[4].slice(parts[4].indexOf('openNewConversation:'), -2) + ').openNewConversation', ctx);
appHandler({ goToNewConversation: go, projectId: 'proj-1' });
googleHandler({ goToNewConversation: go, projectId: 'proj-1' });
if (calls.length !== 5 || calls.some((c) => c !== 'outside-of-project')) {
  console.error('FAIL calls:', calls);
  process.exit(1);
}
console.log('OK');
`
	out, err := exec.Command("node", "-e", snippet).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("v2.42.0 VM check failed: err=%v out=%s", err, string(out))
	}
}
