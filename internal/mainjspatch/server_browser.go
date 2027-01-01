package mainjspatch

import (
	"fmt"
	"regexp"
	"strings"
)

type nativeBrowserSymbols struct {
	hvc string
	yac string
	lyc string
	vwc string
	bbc string
	cbc string
	c9b string
	lp  string
}

func extractNativeBrowserSymbols(source string) nativeBrowserSymbols {
	var sym nativeBrowserSymbols
	if m := regexp.MustCompile(`function (` + ident + `)\(\{className:` + ident + `,testId:` + ident + `,children:` + ident + `\}\)\{var ` + ident + `=` + ident + `\(\),` + ident + `=` + ident + `\(` + ident + `\?"v50":null,\["impression"\]\)`).FindStringSubmatch(source); len(m) >= 2 {
		sym.hvc = m[1]
	}
	if m := regexp.MustCompile(`var (` + ident + `)=\(\{currentUrl:` + ident + `,securityState:` + ident + `,reserveLeadingSlot:` + ident + `,loading:` + ident + `,canGoBack:` + ident + `,canGoForward:` + ident).FindStringSubmatch(source); len(m) >= 2 {
		sym.yac = m[1]
	}
	if m := regexp.MustCompile(`function (` + ident + `)\(\{loading:` + ident + `\}\)\{var \[` + ident + `,` + ident + `\]=\(0,` + ident + `\.useState\)\(` + ident + `\),\[` + ident + `,` + ident + `\]=\(0,` + ident + `\.useState\)\(` + ident + `\?"loading":"idle"\)`).FindStringSubmatch(source); len(m) >= 2 {
		sym.lyc = m[1]
	}
	if m := regexp.MustCompile(`function (` + ident + `)\(` + ident + `,` + ident + `\)\{var ` + ident + `=` + ident + `\(` + ident + `\);` + ident + `=` + ident + `\?\?` + ident + `\(` + ident + `\?\.email\);var ` + ident + `=` + ident + `\(` + ident + `,` + ident + `\),` + ident + `=` + ident + `\(\)\?\.core\.storageService`).FindStringSubmatch(source); len(m) >= 2 {
		sym.vwc = m[1]
	}
	if m := regexp.MustCompile(`function (` + ident + `)\(` + ident + `\)\{try\{\{let ` + ident + `=` + ident + `\(\)\.experiments\["max-media-attachments"\]`).FindStringSubmatch(source); len(m) >= 2 {
		sym.bbc = m[1]
	}
	if m := regexp.MustCompile(`async function (` + ident + `)\(\{dataUrl:` + ident + `,sourceMimeType:` + ident + `,initialInputBox:` + ident + `,maxMedia:` + ident + `,getActiveInputBox:` + ident).FindStringSubmatch(source); len(m) >= 2 {
		sym.cbc = m[1]
	}
	if m := regexp.MustCompile(`function (` + ident + `)\(\)\{var \{getLexicalEditor:` + ident + `,isNested:` + ident + `\}=\(0,` + ident + `\.useContext\)\(` + ident + `\),\{getActiveEditor:` + ident + `,isNoop:` + ident + `\}=\(0,` + ident + `\.useContext\)\((` + ident + `)\);return\{addTextToChat:`).FindStringSubmatch(source); len(m) >= 3 {
		sym.c9b = m[1]
		sym.lp = m[2]
	}
	return sym
}

func buildServerBrowserPaneWrapper(rVar string, sym nativeBrowserSymbols) string {
	if sym.hvc == "" || sym.yac == "" || sym.lyc == "" {
		return fmt.Sprintf(
			`function __agyServerBrowserPane(p){var r=(0,%s.useRef)(null);(0,%s.useEffect)(function(){var el=r.current,fn=globalThis.__AGY_MOUNT_SERVER_BROWSER_PANE__;if(el&&typeof fn==="function")return fn(el,p);},[p?.paneId,p?.inputs?.tabId,p?.inputs?.initialUrl]);return %s.createElement("div",{ref:r,className:"flex flex-col h-full w-full min-w-0 min-h-0 overflow-hidden bg-background text-foreground","data-testid":"builtin-browser-pane"});}`,
			rVar, rVar, rVar,
		)
	}
	histDecl := `var hist=null;`
	if sym.vwc != "" {
		histDecl = fmt.Sprintf(`var hist=%s();`, sym.vwc)
	}
	inCtxDecl := `var inCtx=null;`
	if sym.lp != "" {
		inCtxDecl = fmt.Sprintf(`var inCtx=(0,%s.useContext)(%s);`, rVar, sym.lp)
	}
	chatDecl := `var chatAct=null;`
	if sym.c9b != "" {
		chatDecl = fmt.Sprintf(`var chatAct=%s();`, sym.c9b)
	}
	attachFn := `var attachImg=async function(){};`
	if sym.bbc != "" && sym.cbc != "" {
		attachFn = fmt.Sprintf(
			`var attachImg=async function(du,mt){if(!du||!inCtx?.getActiveInputBox)return;var bx=%s(inCtx.getActiveInputBox);if(bx)await %s({dataUrl:du,sourceMimeType:mt||"image/png",initialInputBox:bx.initialInputBox,maxMedia:bx.maxMedia,getActiveInputBox:inCtx.getActiveInputBox});};`,
			sym.bbc, sym.cbc,
		)
	}
	hasShot := sym.bbc != "" && sym.cbc != "" && sym.lp != ""
	hasPick := sym.c9b != ""
	shotProps := ``
	if hasShot {
		shotProps = `onCaptureScreenshot:function(){Promise.resolve(cRef.current?.captureFullScreenshot?.()||cRef.current?.captureDataUrl?.()).then(function(d){if(d)return attachImg(d,"image/png");}).catch(function(){});},canCaptureScreenshot:canAct&&!inCtx?.isNoop,`
	}
	pickProps := ``
	if hasPick {
		pickProps = `onToggleInspectMode:function(){cRef.current?.toggleInspect?.();},isInspectMode:st.inspectMode,canInspectElement:canAct&&!chatAct?.isNoop,`
	}
	return fmt.Sprintf(
		`function __agyServerBrowserPane(p){var r=(0,%s.useRef)(null),cRef=(0,%s.useRef)(null),uRef=(0,%s.useRef)(""),tRef=(0,%s.useRef)(""),sp=(0,%s.useState)({url:p?.inputs?.initialUrl||"",title:p?.inputs?.pageTitle||"",loading:!1,canGoBack:!1,canGoForward:!1,connected:!!globalThis.__AGY_WCV_BRIDGE_READY__,inspectMode:!1,securityLevel:""}),st=sp[0],setSt=sp[1];%s%s%s%s(0,%s.useEffect)(function(){var el=r.current,fn=globalThis.__AGY_MOUNT_SERVER_BROWSER_PANE__;if(el&&typeof fn==="function")return fn(el,{paneId:p?.paneId,inputs:p?.inputs,onController:function(c){cRef.current=c;},onState:function(nx){setSt(function(pr){return{url:nx.url!==void 0?nx.url:pr.url,title:nx.title!==void 0?nx.title:pr.title,loading:nx.loading!==void 0?!!nx.loading:pr.loading,canGoBack:nx.canGoBack!==void 0?!!nx.canGoBack:pr.canGoBack,canGoForward:nx.canGoForward!==void 0?!!nx.canGoForward:pr.canGoForward,connected:nx.connected!==void 0?!!nx.connected:pr.connected,inspectMode:nx.inspectMode!==void 0?!!nx.inspectMode:pr.inspectMode,securityLevel:nx.securityLevel!==void 0?nx.securityLevel:pr.securityLevel};});if(nx.url&&nx.url!==uRef.current){uRef.current=nx.url;if(hist?.recordNavigation)try{hist.recordNavigation(nx.url);}catch(_){}}if(nx.title&&nx.title!==tRef.current&&typeof globalThis.__AGY_UPDATE_BROWSER_TAB_META__==="function"){tRef.current=nx.title;try{globalThis.__AGY_UPDATE_BROWSER_TAB_META__({paneId:p?.paneId,tabId:p?.inputs?.tabId||p?.paneId,scopeId:p?.inputs?.scopeId,url:nx.url||uRef.current,title:nx.title});}catch(_){}}},onPickElement:function(tx,png){if(tx&&chatAct?.addTextToChat)try{chatAct.addTextToChat(tx);}catch(_){}if(png)void attachImg(png,"image/png").catch(function(){});}});},[p?.paneId,p?.inputs?.tabId]);var secLvl=st.securityLevel||(st.url&&/^https:\/\//i.test(st.url)?"secure":""),sec=st.url&&secLvl?{webContentsId:0,url:st.url,level:secLvl}:void 0,canAct=Boolean(st.connected&&st.url&&st.url!=="about:blank");return %s.createElement(%s,{className:"flex flex-col h-full w-full",testId:"builtin-browser-pane"},%s.createElement("div",{className:"relative flex items-center px-2 py-1 border-b border-border shrink-0",style:{height:40}},%s.createElement(%s,{securityState:sec,currentUrl:st.url,loading:st.loading,canGoBack:st.canGoBack,canGoForward:st.canGoForward,onNavigate:function(u){cRef.current?.navigate?.(u);},onBack:function(){cRef.current?.back?.();},onForward:function(){cRef.current?.forward?.();},onReload:function(){cRef.current?.reload?.();},onOpenExternal:function(){if(st.url)window.open(st.url,"_blank","noopener,noreferrer");},canOpenExternal:Boolean(st.url),onClearSiteData:function(){return cRef.current?.clearSiteData?.();},%s%shistoryEntries:hist?.entries,isTypedHost:hist?.isTypedHost,onDeleteHistoryEntry:hist?.deleteEntry}),%s.createElement(%s,{loading:st.loading})),%s.createElement("div",{ref:r,className:"flex-1 min-h-0 relative overflow-hidden bg-background"}));}`,
		rVar, rVar, rVar, rVar, rVar,
		histDecl, inCtxDecl, chatDecl, attachFn,
		rVar, rVar, sym.hvc, rVar, rVar, sym.yac, shotProps, pickProps, rVar, sym.lyc, rVar,
	)
}

// PatchServerWebviewBrowser keeps built-in Electron WebView browser enabled for Server Mode web clients
// whenever a live Electron WCV bridge is connected on the server (globalThis.__AGY_WCV_BRIDGE_READY__),
// forwards the live Electron Hub windowId as senderWindowId, registers remote Server Mode conversations
// with the headless Electron Hub Browser Actuator, and mounts the exact native Desktop YAc browser toolbar.
func PatchServerWebviewBrowser(source string) (string, int) {
	count := 0
	out := source
	if !strings.Contains(out, "__AGY_WCV_BRIDGE_READY__") {
		re := regexp.MustCompile(`antigravityBrowser:(` + ident + `)===!1\?(` + ident + `)\((` + ident + `\.AntigravityBrowserToolConfigSchema),\{enableBrowserSubagentWebview:!1\}\):void 0`)
		out = re.ReplaceAllStringFunc(out, func(m string) string {
			sub := re.FindStringSubmatch(m)
			if len(sub) != 4 {
				return m
			}
			count++
			return fmt.Sprintf(`antigravityBrowser:(%s===!1&&!globalThis.__AGY_WCV_BRIDGE_READY__)?%s(%s,{enableBrowserSubagentWebview:!1}):void 0`, sub[1], sub[2], sub[3])
		})
	}
	if !strings.Contains(out, "__AGY_HUB_WINDOW_ID__") {
		winRe := regexp.MustCompile(`return (` + ident + `)\}var (` + ident + `)=\["builtinBrowserHost","electronNative","electronAPI"\];function (` + ident + `)\(\)\{if\(typeof window!=="undefined"\)\{if\((` + ident + `)\)return (` + ident + `);`)
		out = winRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := winRe.FindStringSubmatch(m)
			if len(sub) != 6 || sub[1] != sub[4] || sub[1] != sub[5] {
				return m
			}
			count++
			vVar, arrVar, gFn := sub[1], sub[2], sub[3]
			return fmt.Sprintf(`globalThis.__AGY_LOCAL_HUB_WINDOW_ID__=%s;return %s}var %s=["builtinBrowserHost","electronNative","electronAPI"];function %s(){if(typeof window!=="undefined"){if(globalThis.__AGY_WCV_BRIDGE_READY__&&globalThis.__AGY_HUB_WINDOW_ID__)return globalThis.__AGY_HUB_WINDOW_ID__;if(%s)return %s;`, vVar, vVar, arrVar, gFn, vVar, vVar)
		})
	}
	if !strings.Contains(out, "__AGY_REMOTE_CONVOS__") {
		qudRe := regexp.MustCompile(`(function ` + ident + `\(` + ident + `\)\{if\(!` + ident + `\)return\[\];var (` + ident + `)=new Set,` + ident + `=(` + ident + `)\(` + ident + `\);` + ident + `\(` + ident + `\)\|\|\(` + ident + `=` + ident + `\(` + ident + `,` + ident + `\),` + ident + `\(` + ident + `\)\|\|` + ident + `\.add\(` + ident + `\)\);)(return Array\.from\((` + ident + `)\)\.sort\(\)\})`)
		out = qudRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := qudRe.FindStringSubmatch(m)
			if len(sub) != 6 || sub[2] != sub[5] {
				return m
			}
			count++
			return fmt.Sprintf(`%sif(globalThis.__AGY_REMOTE_CONVOS__)for(var _rc of globalThis.__AGY_REMOTE_CONVOS__)_rc&&%s.add(_rc);%s`, sub[1], sub[2], sub[4])
		})
	}
	if !strings.Contains(out, "__AGY_SERVER_DOWNLOADS_API__") {
		xacRe := regexp.MustCompile(`(function ` + ident + `\(\)\{var ` + ident + `=` + ident + `\(\)\.get\("electronNativeFeature"\))(,` + ident + `=` + ident + `\?\.onWebviewDownloadProgress)`)
		out = xacRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := xacRe.FindStringSubmatch(m)
			if len(sub) != 3 {
				return m
			}
			count++
			return sub[1] + `||(globalThis.__AGY_WCV_BRIDGE_READY__?globalThis.__AGY_SERVER_DOWNLOADS_API__:void 0)` + sub[2]
		})
	}
	if !strings.Contains(out, "persist:hub-browser-shared") {
		ksRe := regexp.MustCompile(`(function ` + ident + `\(` + ident + `\)\{)(return\(` + ident + `=` + ident + `\?\.trim\(\)\.toLowerCase\(\)\)\?` + "`" + `persist:hub-browser-\$\{` + ident + `\(` + ident + `\)\.toString\(16\)\.padStart\(8,"0"\)\}` + "`" + `:"persist:hub-browser-anonymous"\})`)
		out = ksRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := ksRe.FindStringSubmatch(m)
			if len(sub) != 3 {
				return m
			}
			count++
			return sub[1] + `if(globalThis.__AGY_SHARED_BROWSER_SESSION__||globalThis.__AGY_WCV_BRIDGE_READY__)return"persist:hub-browser-shared";` + sub[2]
		})
	}
	if !strings.Contains(out, "__AGY_AUTO_OPEN_BROWSER_PANE__") {
		pudMatch := regexp.MustCompile(`function ` + ident + `\(` + ident + `\)\{if\(!` + ident + `\)return\[\];var ` + ident + `=new Set,` + ident + `=(` + ident + `)\(` + ident + `\);`).FindStringSubmatch(out)
		oosMatch := regexp.MustCompile(`(?s)openOrSelectTab:\(\{conversationId:` + ident + `,tabId:` + ident + `,url:` + ident + `,title:` + ident + `,background:` + ident + `,\s*agentOwned:` + ident + `.*?(` + ident + `)\(` + ident + `,` + ident + `\).*?(` + ident + `)\(` + ident + `\.dispatch,\{panelScope:` + ident + `,tabId:` + ident + `,keepOpen:!0,background:!?` + ident + `,deferActivation:!?` + ident + `,content:\{type:"customView",\s*customView:\{customPaneKey:"browser",serializedInputs:` + ident + `\}\}\}\);` + ident + `&&\(` + ident + `\.dispatch\((` + ident + `)\(\{panelScope:` + ident + `,isOpen:!0,dismissTransientCollapse:!1\}\)\),` + ident + `\.dispatch\((` + ident + `)\(\{panelScope:` + ident + `,tabId:` + ident + `\}\)\)`).FindStringSubmatch(out)
		if len(pudMatch) >= 2 && len(oosMatch) >= 5 {
			pudFn, rvFn, wuFn, gsFn, tsFn := pudMatch[1], oosMatch[1], oosMatch[2], oosMatch[3], oosMatch[4]
			yudRe := regexp.MustCompile(`(?s)(function ` + ident + `\(\)\{var ` + ident + `=` + ident + `\(\),` + ident + `=\(0,(` + ident + `)\.useContext\)\(` + ident + `\),` + ident + `=` + ident + `\?\.subscribeToAgentBrowserRequests.*?var (` + ident + `)=` + ident + `\(\);)`)
			out = yudRe.ReplaceAllStringFunc(out, func(m string) string {
				sub := yudRe.FindStringSubmatch(m)
				if len(sub) != 4 {
					return m
				}
				count++
				reactVar, storeVar := sub[2], sub[3]
				hook := fmt.Sprintf(
					`(0,%s.useEffect)(function(){if(!globalThis.__AGY_WCV_BRIDGE_READY__)return;globalThis.__AGY_GET_ACTIVE_CONVO_ID__=function(){try{var st=%s.getState(),a=%s(st);return a?(%s(st,a)||a):"";}catch(_){return"";}};globalThis.__AGY_AUTO_OPEN_BROWSER_PANE__=function(inf){try{var st=%s.getState(),act=%s(st),rs=inf&&inf.scopeId?String(inf.scopeId):"",sc=rs&&rs!=="global"&&rs!=="home"?%s(st,rs):act;if(!sc)sc=act;if(!sc)return!1;if(act&&%s(st,act)!==%s(st,sc))return!1;var rc=%s(st,sc)||sc,ps={kind:"cascadeId",cascadeId:rc},tid=String(inf&&inf.tabId||"server-browser-agent"),ser=JSON.stringify({tabId:tid,agentTabId:inf&&inf.agentOwned?tid:void 0,scopeId:rc,initialUrl:inf&&inf.url||"",entryUrl:inf&&inf.url||"",pageTitle:inf&&inf.title||void 0});%s(%s.dispatch,{panelScope:ps,tabId:tid,keepOpen:!0,background:!1,deferActivation:!1,content:{type:"customView",customView:{customPaneKey:"browser",serializedInputs:ser}}});%s.dispatch(%s({panelScope:ps,isOpen:!0,dismissTransientCollapse:!1}));%s.dispatch(%s({panelScope:ps,tabId:tid}));return!0;}catch(_){return!1;}};globalThis.__AGY_UPDATE_BROWSER_TAB_META__=function(inf){try{var st=%s.getState(),act=%s(st),rs=inf&&inf.scopeId?String(inf.scopeId):"",sc=rs&&rs!=="global"&&rs!=="home"?%s(st,rs):act;if(!sc||!inf||!inf.tabId)return;var rc=%s(st,sc)||sc,ps={kind:"cascadeId",cascadeId:rc},ser=JSON.stringify({tabId:String(inf.tabId),scopeId:rc,initialUrl:inf.url||"",entryUrl:inf.url||"",pageTitle:inf.title||void 0});%s(%s.dispatch,{panelScope:ps,tabId:String(inf.tabId),keepOpen:!0,background:!0,deferActivation:!0,content:{type:"customView",customView:{customPaneKey:"browser",serializedInputs:ser}}});}catch(_){}};return function(){delete globalThis.__AGY_AUTO_OPEN_BROWSER_PANE__;delete globalThis.__AGY_UPDATE_BROWSER_TAB_META__;delete globalThis.__AGY_GET_ACTIVE_CONVO_ID__;};},[%s]);`,
					reactVar,
					storeVar, pudFn, rvFn,
					storeVar, pudFn, rvFn, rvFn, rvFn, rvFn, wuFn, storeVar, storeVar, gsFn, storeVar, tsFn,
					storeVar, pudFn, rvFn, rvFn, wuFn, storeVar,
					storeVar,
				)
				return sub[1] + hook
			})
		}
	}
	if !strings.Contains(out, "__AGY_STOP_AGENT_BROWSER__") {
		stopRe := regexp.MustCompile(`(stopAgentBrowser:\(` + ident + `,` + ident + `,` + ident + `\)=>\{)`)
		if loc := stopRe.FindStringIndex(out); loc != nil {
			// Insert after `M.current=ua;` (outside the preceding `let ..., ua=...;` declaration list).
			laRe := regexp.MustCompile(`(` + ident + `\.current=` + ident + `;)(` + ident + `=new ` + ident + `\(\{pool:` + ident + `\(\),paneHost:(` + ident + `),)`)
			out = laRe.ReplaceAllStringFunc(out, func(m string) string {
				sub := laRe.FindStringSubmatch(m)
				if len(sub) != 4 {
					return m
				}
				count++
				return fmt.Sprintf(`%sglobalThis.__AGY_STOP_AGENT_BROWSER__=function(sc){try{%s.stopAgentBrowser(String(sc||""),"",!1);return!0;}catch(_){return!1;}};%s`, sub[1], sub[3], sub[2])
			})
		}
	}
	if !strings.Contains(out, "__AGY_ACTUATOR_READVERTISE__") {
		mudRe := regexp.MustCompile(`((` + ident + `)\.register\(` + ident + `\.client\);)(return\{reportTakeover:\(` + ident + `,` + ident + `\)=>\s*\{` + ident + `\.onUserTakeoverChanged\(` + ident + `,` + ident + `\)\},readvertise:\(\)=>\{` + ident + `\.readvertise\(\)\})`)
		out = mudRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := mudRe.FindStringSubmatch(m)
			if len(sub) != 4 {
				return m
			}
			count++
			return fmt.Sprintf(`%sglobalThis.__AGY_ACTUATOR_READVERTISE__=function(_id){if(_id){var _s=(globalThis.__AGY_REMOTE_CONVOS__=globalThis.__AGY_REMOTE_CONVOS__||new Set);_s.delete(String(_id));_s.add(String(_id));while(_s.size>200)_s.delete(_s.values().next().value);}%s.readvertise()};%s`, sub[1], sub[2], sub[3])
		})
	}
	if !strings.Contains(out, "__AGY_MOUNT_SERVER_BROWSER_PANE__") {
		bapRe := regexp.MustCompile(`\.\.\.\((` + ident + `)\.electronWebviewBrowser&&(` + ident + `)\?\[\{runtimeGating:\{host:\[(` + ident + `)\.Electron\],customFlag:"enable-hub-builtin-browser"\},feature:(` + ident + `)\.electronWebviewBrowser\}\]:\[\]\)\]\}`)
		out = bapRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := bapRe.FindStringSubmatch(m)
			if len(sub) != 5 || sub[1] != sub[4] {
				return m
			}
			count++
			aVar, dVar, ejVar := sub[1], sub[2], sub[3]
			return fmt.Sprintf(
				`...(%s.electronWebviewBrowser&&%s?[{runtimeGating:{host:[%s.Electron],customFlag:"enable-hub-builtin-browser"},feature:%s.electronWebviewBrowser}]:[]),...(globalThis.__AGY_WCV_BRIDGE_READY__&&%s.electronWebviewBrowser?[{runtimeGating:{host:[%s.Web.Desktop,%s.Web.Mobile]},feature:{...%s.electronWebviewBrowser,engine:"extension",showInOverviewPanel:!0,content:__agyServerBrowserPane}}]:[])]}`,
				aVar, dVar, ejVar, aVar, aVar, ejVar, ejVar, aVar,
			)
		})
		sym := extractNativeBrowserSymbols(out)
		hvcRe := regexp.MustCompile(`var (` + ident + `)=(` + ident + `)=>\{var (` + ident + `)=(` + ident + `)\((` + ident + `)\(\)\);return (` + ident + `)\?(` + ident + `)\.createElement\((` + ident + `)\.content,\{\.\.\.(` + ident + `),browserPane:(` + ident + `)\}\):null\}`)
		out = hvcRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := hvcRe.FindStringSubmatch(m)
			if len(sub) != 11 || sub[2] != sub[9] || sub[3] != sub[6] || sub[3] != sub[8] || sub[3] != sub[10] {
				return m
			}
			count++
			return buildServerBrowserPaneWrapper(sub[7], sym) + m
		})
	}
	return out, count
}
