package dashboard

import "testing"

func TestWorkReceiptsShowWholeTurnSpendOnlyWhenOpened(t *testing.T) {
	page := `<!doctype html><div id="thread"><div id="thread-inner"></div></div>
<div id="composer-wrap"><textarea id="msg-input"></textarea><button id="send-btn"></button></div><button id="jump-latest" hidden></button>
<script type="module">
import { S } from '/state.js';
import { renderInteractionPages } from '/views/chat.js';
import { assert, run, until } from '/__harness.js';
run(async () => {
  S.view='chat'; S.stats={name:'Fixture'};
  let n=0;
  const row=(kind,role,id,turn,content,extra={})=>({id,sequence:String(++n),kind,role,turn_id:turn,content,details:{},...extra});
  const step=(turn,name,outcome)=>[
    row('tool_call','system','call-'+name,turn,'{}',{details:{tool:'read'}}),
    row('tool_result','system','result-'+name,turn,'step ended',{related_id:'call-'+name,outcome,details:{tool:'read'}})];
  const rows=[row('message','operator','start','A','Start'),...step('A','1','succeeded'),
    ...step('A','2','succeeded'),row('message','operator','steer','A','Continue'),
    ...step('A','3','succeeded'),...step('B','4','cancelled'),...step('C','5','failed'),...step('D','6','succeeded'),
    row('message','resident','end','A','Finished')];
  let lookups=0, nowComplete=false;
  const real=window.fetch;
  window.fetch=(url,options)=>{
    if (!String(url).startsWith('/interaction/turn-spend?')) return real(url,options);
    ++lookups;
    const q=new URL(url,location.href).searchParams, ids=q.getAll('turn_id');
    assert(q.get('identity')==='fixture' && q.get('source')==='recorded' && q.get('incarnation')==='disk','wrong history owner');
    assert(new Set(ids).size===ids.length,'a turn was read twice');
    const observed={A:{tokens:42,complete:true},B:{tokens:7,complete:false},C:{tokens:0,complete:true}};
    if(nowComplete) observed.D={tokens:1,complete:true};
    return Promise.resolve(new Response(JSON.stringify(Object.fromEntries(ids.filter(id=>id in observed).map(id=>[id,observed[id]])))));
  };
  const draw=()=>renderInteractionPages(new Map([['recorded',{identity:'fixture',incarnation:'disk',rows}],
    ['transient',{identity:'fixture',incarnation:'memory',rows:[]}]]),()=>{},false);
  draw();
  const boxes=[...document.querySelectorAll('.turn-receipt > details')];
  assert(boxes.length===2,'one turn should span both receipts');
  assert(boxes.every(box=>box.querySelector('.receipt-spend')),'work receipt lacks whole-turn usage');
  assert(lookups===0,'closed receipt asked for spend');
  boxes[0].open=true; boxes[1].open=true;
  const lines=box=>[...box.querySelectorAll('.receipt-spend li')].map(e=>e.textContent);
  await until(()=>lines(boxes[0]).length===1 && lines(boxes[1]).length===4);
  assert(lookups===2,'one read for each opened receipt');
  assert(lines(boxes[0]).join('|')==='Whole turn A · 42 tokens','repeated steps counted as separate charges');
  const expected=['Whole turn A · 42 tokens','Whole turn B · at least 7 tokens','Whole turn C · 0 tokens','Whole turn D · token usage unknown'];
  assert(lines(boxes[1]).join('|')===expected.join('|'),'partial, zero, absent or mixed attribution: '+lines(boxes[1]).join('|'));
  nowComplete=true; draw();
  expected[3]='Whole turn D · 1 token';
  await until(()=>lines(boxes[1]).includes(expected[3]));
  assert(lines(boxes[1]).join('|')===expected.join('|'),'readback duplicated or relabelled turn usage');
});
</script>`
	runPageInEngines(t, page, chatModuleRig(t))
}
