import hashlib
import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Lock

seed = Path('/opt/packaged-wall/signed-fixture')
out = Path('/root/stock-audit')
lock = Lock()
issued_ids = set()
marker = 'D601_PUBLIC_SHELL_CHECK'
model = 'org/d601-fixture'
callid = 'call_d601_shell'
verb = '/usr/lib/aii-test-clients/printf stock-shell-ok'
paths={'/genesis/bundle':'ring0','/genesis/pubkey':'root_key','/v1/ring5/bundle':'ring5_bundle','/v1/ring5/pubkey.bundle':'ring5_pubkey_bundle','/v1/ring5/manifest':'ring5_manifest','/bootstrap/pubkey.bundle':'bootstrap_key','/bootstrap':'bootstrap_packet'}
def record(**fields):
    with (out/'requests.jsonl').open('a') as f: f.write(json.dumps(fields,sort_keys=True)+'\n')
class Fixture(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def reply(self,status,body,ctype='application/json',extra=None):
        self.send_response(status); self.send_header('Content-Type',ctype); self.send_header('Content-Length',str(len(body)))
        for key,val in (extra or {}).items(): self.send_header(key,val)
        self.end_headers(); self.wfile.write(body)
    def do_GET(self):
        if self.path in paths:
            data=(seed/paths[self.path]).read_bytes()
            record(kind='signed-bytes',path=self.path,sha256=hashlib.sha256(data).hexdigest())
            return self.reply(200,data,extra={'X-Genesis-Token':'d601-local-session'} if self.path=='/genesis/bundle' else None)
        if self.path in ('/v1/models','/models'):
            row={'id':model,'object':'model','context_length':131072,'max_model_len':131072,'max_output_tokens':8192}
            return self.reply(200,json.dumps({'object':'list','data':[row]}).encode())
        record(kind='unknown-get',path=self.path[:120]); self.reply(404,b'{}')
    def do_POST(self):
        if self.path!='/v1/chat/completions': record(kind='unknown-post',path=self.path[:120]); return self.reply(404,b'{}')
        n=int(self.headers.get('Content-Length',0))
        if not 0<n<8*1024*1024: return self.reply(413,b'{}')
        body=json.loads(self.rfile.read(n)); msgs=body.get('messages',[])
        users=[str(m.get('content','')) for m in msgs if m.get('role')=='user']
        last_user=users[-1] if users else ''
        ident=callid
        command=verb
        has_marker=marker in last_user
        tools=[t.get('function',{}).get('name') for t in body.get('tools',[])]
        observed=[m for m in msgs if m.get('role')=='tool' and m.get('tool_call_id')==ident]
        with lock:
            emit=has_marker and ident not in issued_ids and not observed and 'shell' in tools and body.get('tool_choice')!='none'
            if emit: issued_ids.add(ident)
            record(kind='completion',call=ident,marker=has_marker,tools=tools if has_marker else [],tool_choice=body.get('tool_choice'),issued=emit,returned=len(observed),result=[str(m.get('content',''))[:1200] for m in observed],stream=bool(body.get('stream')))
        response={'role':'assistant','content':'D601 fixture turn complete.' if has_marker else 'Hello, I am the release fixture.'}
        reason='stop'
        if emit:
            response['content']=None; response['tool_calls']=[{'id':ident,'type':'function','function':{'name':'shell','arguments':json.dumps({'command':command})}}]; reason='tool_calls'
        base={'id':'chatcmpl-d601','model':model,'created':1795369000}
        if body.get('stream'):
            delta={k:v for k,v in response.items() if v is not None}
            if emit: delta['tool_calls'][0]['index']=0
            def sse(d,finish): return 'data: '+json.dumps(dict(base,object='chat.completion.chunk',choices=[{'index':0,'delta':d,'finish_reason':finish}]))+'\n\n'
            payload=(sse(delta,None)+sse({},reason)+'data: [DONE]\n\n').encode()
            return self.reply(200,payload,'text/event-stream')
        self.reply(200,json.dumps(dict(base,object='chat.completion',choices=[{'index':0,'message':response,'finish_reason':reason}])).encode())
ThreadingHTTPServer(('127.0.0.1',18721),Fixture).serve_forever()
