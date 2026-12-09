package dashboard

import "testing"

func TestTheSandboxSwitchWarnsBeforeItAsksAndShowsOnlyWhatTheHostConfirmed(t *testing.T) {
	page := permissionsPageMarkup + `<script type="module">
import { S } from './state.js';
import { connect } from './ws.js';
import { renderPlugins } from './views/plugins.js';
import { assert, run } from './__harness.js';
` + offerSettingsJS + `run(() => {
 const sockets=[];
 window.setTimeout=()=>1;window.clearTimeout=()=>{};
 window.WebSocket=class {
   constructor(){this.readyState=0;this.frames=[];sockets.push(this);}
   send(bytes){this.frames.push(JSON.parse(bytes));}
   recv(frame){this.onmessage({data:JSON.stringify(frame)});}
 };
 S.view='plugins';S.identityExists=true;S.providersLoaded=true;S.config=` + permissionsPageConfigJS + `;S.tools=[];S.stats={name:'Taylor'};
 connect();const socket=sockets.at(-1);socket.readyState=1;socket.onopen();
 const el=id=>document.getElementById(id), one=sel=>document.querySelector(sel);
 const words=()=>el('plugins-stack').textContent;
 const asked=()=>socket.frames.filter(f=>f.type==='sandbox_switch');
 const box=()=>el('sbx-off');
 const tick=()=>{ assert(!box().disabled,'the box was clicked while disabled'); box().checked=!box().checked; box().dispatchEvent(new Event('change',{bubbles:true})); };
 const host=(off,id)=>socket.recv({type:'sandbox',request_id:id,sandbox:{root:'/home',extra_roots:['/project'],off}});
 renderPlugins();
 host(false);
 assert(box() && !box().checked && !box().disabled && !one('[data-sandbox-warning]') && !one('[data-sandbox-off]'),'a sandbox that is on shows an unticked box and no warning');
 const reach=()=>one('[data-folders]').getAttribute('aria-describedby');
 assert(reach()==='sbx-hint' && one('#sbx-hint').textContent==="Taylor's structured file tools and plugins granted files reach only these folders. Shell commands follow the rules below and have no network rule.",'while it is on the folders are said to be their reach: '+(one('#sbx-hint')||{}).textContent);
 const checkLines=(sel,minCount)=>{const root=one(sel);assert(root,'missing '+sel);const ps=[...root.querySelectorAll('p')];assert(ps.length>=minCount,sel+' rendered too few lines: '+ps.length);for(const p of ps){const n=p.textContent.trim().split(/\s+/).length;assert(n<=25,sel+' line exceeds 25 words ('+n+'): '+p.textContent);}return root.textContent;};
 const rulesOnText=checkLines('[data-sandbox-rules]',6);
 assert(rulesOnText.includes('macOS Seatbelt, non-root Linux bubblewrap, Windows Low integrity') && rulesOnText.includes('the shell wall has no network rule') && rulesOnText.includes('on Linux and macOS, network goes only through the host broker under a grant') && rulesOnText.includes('On Windows, the launcher requests no network access for native plugins. A Windows 11 test confirmed blocking in that configuration.') && rulesOnText.includes('not repeated for 0.2.3') && !rulesOnText.includes('in-process wall is best-effort'),'while sandbox is on the rules hint must describe OS wall, no shell network rule, and platform-scoped native plugins: '+rulesOnText);

 tick();
 assert(asked().length===0,'ticking the box sent a request');
 assert(el('sbx-off-allow').textContent==='Allow' && el('sbx-off-cancel').textContent==='Cancel','the warning has exactly Allow and Cancel');
 assert(!box().checked && box().disabled,'the box shows off before the host was even asked');
 const warning=one('[data-sandbox-warning]').textContent;
 for (const says of ['read, change and delete any file','your own documents','Nothing is held back from their own file and shell tools','their own record, keys and database, your saved API keys',"other identities' records and keys on this account","this account's permissions are the only limit",'A plugin you granted files still reaches only their home','until you untick this box, through restarts too','SAFE turns it back on, whatever this box says.'])
   assert(warning.includes(says),'the warning does not say: '+says);
 const paragraphs=[...one('[data-sandbox-warning] [data-announce]').children].map(d=>d.textContent);
 assert(paragraphs[0]==='Turn the sandbox off?' && paragraphs[1]==="With the sandbox off they are no longer kept to their home and the folders listed here. Their tools, the shell included, can read, change and delete any file this computer's account can: your own documents, and the keys and sign-ins other programs have saved.",'the first paragraph is not as approved: '+paragraphs.slice(0,2).join(' | '));
 assert(paragraphs[2]==="Nothing is held back from their own file and shell tools: their own record, keys and database, your saved API keys, other identities' records and keys on this account, this program's own files, and what other programs on this account have open. For those tools, this account's permissions are the only limit. Turn it off only for work that needs it, and only for an identity you trust with this account.",'the second paragraph does not say what off exposes, whole: '+paragraphs[2]);
 for (const never of ['That wall does not move','stays closed','nothing more','still refuse','checks their tools make','Not kept'])
   assert(!warning.includes(never),'the warning still says: '+never);

 el('sbx-off-cancel').click();
 assert(asked().length===0 && !one('[data-sandbox-warning]') && !box().checked && !box().disabled,'Cancel must close the warning, send nothing and leave the box unticked');

 tick();el('sbx-off-allow').click();
 assert(asked().length===1 && asked()[0].sandbox_off===true,'Allow must send exactly one request to turn the sandbox off');
 assert(!box().checked && box().disabled && !one('[data-sandbox-warning]') && words().includes('Waiting for the runtime to confirm'),'while the host has not answered the box is not ticked');
 host(false,'another-page');
 assert(!box().checked && box().disabled,'an answer to another request confirmed this one');
 host(true,asked()[0].request_id);
 assert(box().checked && !box().disabled,'the host confirmed off and the box does not show it');
 const offText=checkLines('[data-sandbox-off]',3);
 assert(offText.includes('The sandbox is off.') && offText.includes('no operating-system wall and no network rule') && offText.includes('native plugins keep their wall'),'while it is off the card says what off exposes: '+offText);
 const rulesOffText=checkLines('[data-sandbox-rules]',5);
 assert(rulesOffText.includes('While the sandbox is off, adding or removing a folder changes only where plugins granted files may reach.') && rulesOffText.includes('A Windows 11 test confirmed blocking in that configuration.') && rulesOffText.includes('not repeated for 0.2.3') && !rulesOffText.includes('still block'),'while sandbox is off the bottom hint must not contradict the off state: '+rulesOffText);
 assert(!one('#sbx-hint') && !words().includes('only here') && reach()==='sbx-offline' && one('#sbx-offline'),'WHILE IT IS OFF THE FOLDERS ARE STILL SAID TO BE THEIR ONLY REACH');
 assert(one('[data-roots-idle]') && words().includes('/project') && !words().includes('their world is their home tree'),'while it is off the roots are shown as not limiting them');

 tick();
 assert(asked().length===2 && asked()[1].sandbox_off===false && !one('[data-sandbox-warning]'),'unticking must ask at once, with no warning');
 assert(box().checked && box().disabled,'the box shows on before the host confirmed it');
 socket.recv({type:'error',request_id:asked()[1].request_id,message:'fixture: not saved'});
 assert(words().includes('fixture: not saved The sandbox is off.') && box().checked && !box().disabled,'a refused switch must leave the box on what the host holds, and say it');
 const reread=socket.frames.at(-1);
 assert(reread.type==='query' && reread.query==='sandbox','after a refusal the page must read the state again');
 host(true,reread.request_id);
 tick();host(false,asked().at(-1).request_id);
 assert(asked().length===3 && !box().checked && !one('[data-sandbox-off]') && words().includes('The sandbox is on.'),'the host confirmed on and the card does not show it');
 assert(reach()==='sbx-hint' && one('#sbx-hint'),'back on, the folders are not said to be their reach again');

 tick();el('sbx-off-allow').click();
 socket.recv({type:'error',request_id:asked().at(-1).request_id,message:'fixture: config could not be saved'});
 assert(asked().length===4 && words().includes('fixture: config could not be saved The sandbox is still on.') && !box().checked && !one('[data-sandbox-off]'),'a failed save must leave the box unticked and say the sandbox is still on');

 tick();assert(one('[data-sandbox-warning]'),'the warning did not open');
 host(true);
 assert(box().checked && !one('[data-sandbox-warning]') && one('[data-sandbox-off]'),'a state another page changed must be shown');
 host(false);
 assert(!box().checked && !one('[data-sandbox-off]'),'a state another page changed back must be shown');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,held:'words with no code'}});
 assert(!one('[data-sandbox-held]'),'the held line is drawn by the code the host sends, not by its words');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,held_why:'SIBLINGS_UNLISTED',held:'The saved setting is off, but the sandbox stays on: fixture reason'}});
 assert(!box().checked && !box().disabled && one('[data-sandbox-held]') && one('[data-sandbox-held]').textContent==='The saved setting is off, but the sandbox stays on: fixture reason','a sandbox held on must say why');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,held_why:'SAFE',held:'SAFE holds: fixture'}});
 assert(!box().checked && box().disabled && one('[data-sandbox-held]').textContent==='SAFE holds: fixture','a sandbox SAFE holds on must not offer the box');
 // In SAFE the folders are kept and not applied: listed, idle, and said by the held line, not by "only here".
 const idleRows=()=>document.querySelectorAll('.permissions__row--idle').length;
 assert(reach()==='sbx-held' && !one('#sbx-hint') && idleRows()===1 && words().includes('/project'),'in SAFE the listed folders must be shown idle and described by the held line');
 // The whole card in SAFE: no line says a folder widens their reach now; the held line says why it does not.
 const login=one('[data-login-places]'), loginSaid=login ? login.textContent : '';
 assert(loginSaid.startsWith('While the sandbox is on, their tools do not write the places your login loads') && !loginSaid.includes('Their commands can change anything else in a folder you add.'),'in SAFE the login places line says the protection and not the reach of an added folder: '+JSON.stringify(loginSaid));
 const said=[...one('[data-folders]').querySelectorAll('.permissions__hint, [data-sandbox-held]')].map(e=>e.textContent);
 assert(JSON.stringify(said)===JSON.stringify(['An absolute path on this computer.',loginSaid,'SAFE holds: fixture','their tools reach every file this account can']),'in SAFE the card says: '+JSON.stringify(said));
 el('sbx-add').value='/later';el('sbx-grant').click();
 const added=socket.frames.at(-1);
 assert(added.type==='sandbox_add' && added.root==='/later','in SAFE a folder is still sent to be saved');
 socket.recv({type:'sandbox',request_id:added.request_id,sandbox:{root:'/home',extra_roots:['/project','/later'],off:false,held_why:'SAFE',held:'SAFE holds: fixture'}});
 assert(words().includes('Sandbox roots saved. The change applies at the next start that passes.') && idleRows()===2,'in SAFE a saved folder must be said to apply at the next start that passes');
 // No access token is asked for: the box is not offered until one is, and the card says where to turn it on, in the host's words.
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,held_why:'ACCESS_TOKEN_OFF',held:'The sandbox stays on: fixture token line.'}});
 assert(!box().checked && box().disabled && !one('[data-sandbox-warning]') && one('[data-sandbox-held]').textContent==='The sandbox stays on: fixture token line.','with no access token asked for the box must not be offered');
 assert(idleRows()===0 && reach()==='sbx-hint','held on for another reason, the folders are in force and said to be their reach');
 host(false);
 assert(!box().disabled && !one('[data-sandbox-held]'),'a setting in force shows no held line and offers the box');
 // With the sandbox off nothing is kept, so neither the warning nor the card names a place as kept or not kept.
 tick();
 assert(!one('[data-sandbox-not-kept]') && !/not kept|still refuse/i.test(one('[data-sandbox-warning]').textContent),'the warning names a kept place');
 el('sbx-off-cancel').click();
 host(true);
 assert(!one('[data-sandbox-not-kept]') && !/not kept|still refuse/i.test(one('[data-sandbox-off]').textContent),'while off the card names a kept place');
 host(false);
 // Where the wall labels the home and the listed folders (Windows), the card says so, in the host's words, as text.
 assert(!one('[data-sandbox-labelled]'),'no label line where the host sends none');
 socket.recv({type:'sandbox',sandbox:{root:'C:\\home',extra_roots:['D:\\project'],off:false,labelled:'fixture <b>label</b> line'}});
 assert(one('[data-sandbox-labelled]') && one('[data-sandbox-labelled]').textContent==='fixture <b>label</b> line','the card must show the host\'s label line as text');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,account_home_reach:'narrow',account_home_scope:'linux'}});
 assert(!one('[data-sandbox-home-writable]'),'narrow roots must not render a home-wide writable warning');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/acct'],off:false,account_home_reach:'covered',account_home_scope:'linux'}});
 const homeCovLinux=checkLines('[data-sandbox-home-writable="covered"]',2);
 assert(homeCovLinux.includes("account's home directory") && homeCovLinux.includes('terminal opens outside the wall'),'Linux covered roots must render earned terminal-startup warning: '+homeCovLinux);
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/acct'],off:false,account_home_reach:'covered',account_home_scope:'darwin'}});
 const homeCovMac=checkLines('[data-sandbox-home-writable="covered"]',1);
 assert(homeCovMac.includes('home folder granted') && homeCovMac.includes('shell settings files') && !homeCovMac.includes('outside the wall') && !homeCovMac.includes('later'),'macOS covered roots must state the measured scope without startup-effect claim: '+homeCovMac);
 socket.recv({type:'sandbox',sandbox:{root:'C:\\Users\\alice',extra_roots:[],off:false,account_home_reach:'covered',account_home_scope:'windows'}});
 const homeCovWin=checkLines('[data-sandbox-home-writable="covered"]',1);
 assert(homeCovWin.includes("this account's local home") && homeCovWin.includes('standard PowerShell profile and Startup locations') && !homeCovWin.includes('outside the wall') && !homeCovWin.includes('later') && !homeCovWin.includes('runs'),'Windows covered roots must state the local-home wording without execution claim: '+homeCovWin);
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/acct'],off:false,account_home_reach:'covered',account_home_scope:'neutral'}});
 const homeCovNeutral=checkLines('[data-sandbox-home-writable="covered"]',2);
 assert(homeCovNeutral.includes("account's home directory") && homeCovNeutral.includes("no promise about this account's own settings files") && !homeCovNeutral.includes('terminal') && !homeCovNeutral.includes('outside the wall'),'Mobile/neutral covered roots must render neutral settings sentence without terminal specifics: '+homeCovNeutral);
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:true,account_home_reach:'covered',account_home_scope:'linux'}});
 const homeCovOff=checkLines('[data-sandbox-home-writable="covered"]',1);
 assert(homeCovOff.includes('With the sandbox off') && homeCovOff.includes("account's home directory") && !homeCovOff.includes('outside the wall') && one('[data-sandbox-off]'),'sandbox off must render one-line home reach without outside-the-wall phrasing: '+homeCovOff);
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:[],off:false,account_home_reach:'narrow',account_home_scope:'linux'}});
 assert(!one('[data-sandbox-home-writable]'),'returning to walled narrow roots must clear the home-wide writable warning');
 socket.recv({type:'sandbox',sandbox:{root:'/home',extra_roots:['/project'],off:false,account_home_reach:'unknown',account_home_scope:'linux'}});
 const homeUnk=checkLines('[data-sandbox-home-writable="unknown"]',1);
 assert(homeUnk.includes('could not read') && homeUnk.includes('unknown') && !homeUnk.includes('only here'),'unknown lookup must render a neutral status: '+homeUnk);
 host(false);

 tick();el('sbx-off-allow').click();
 const before=socket.frames.length;
 socket.readyState=3;socket.onclose();
 assert(words().includes('It is not known whether the sandbox was changed') && !box().checked && !box().disabled,'a lost connection must not tick the box');
 assert(socket.frames.length===before,'a lost connection replayed the request');
 tick();el('sbx-off-allow').click();
 assert(socket.frames.length===before && words().includes('Not connected. The sandbox was not changed.') && !box().checked,'Allow while not connected must send nothing and say so');
});
</script>`
	runPageInEngines(t, page, permissionsPageModules(t))
}

// permissionsPageMarkup is the page the choosers wire, with Plugins and
// permissions' own stack: the folders and the tools are drawn there.
const permissionsPageMarkup = substratePageMarkup + `<div id="plugins-stack"></div>
`

// permissionsPageConfigJS is a configuration Plugins and permissions draws
// with no plugin installed.
const permissionsPageConfigJS = `{llm:{},dashboard:{},prompt:{},witness:{},logs:{},agency:{},restart_required:[],plugins:{autoload:'T1',catalog:[],catalog_url:'',auth_profiles:[],providers:[],installed:[]}}`

// permissionsPageModules serves the real ws.js, Settings, Plugins and
// permissions and util.js over the socket's stubs: a card on the page is
// driven over the page's own socket.
func permissionsPageModules(t *testing.T) map[string][]byte {
	t.Helper()
	ws, err := staticFS.ReadFile("static/ws.js")
	if err != nil {
		t.Fatal(err)
	}
	modules := wsPageModules(ws, []byte(`export const S={providers:[]};`))
	for _, file := range []string{"views/settings.js", "views/plugins.js", "util.js"} {
		data, err := staticFS.ReadFile("static/" + file)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+file] = data
	}
	return modules
}
