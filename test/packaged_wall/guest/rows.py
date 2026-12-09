import json, sqlite3, sys
from pathlib import Path
db=Path('/home/wallcheck/.aii/identity-0/data/aii.db')
if not db.is_file(): raise SystemExit('no synthetic fixture database')
c=sqlite3.connect(db.as_uri()+'?mode=ro',uri=True)
c.row_factory=sqlite3.Row
table={x[1] for x in c.execute('pragma table_info(conversations)')}
keep=['id','turn_id','kind','related_id','content','outcome','source_id','details']
cols=','.join(k for k in keep if k in table)
rs=c.execute('select '+cols+' from conversations where kind in ("tool_call","tool_result")').fetchall()
rows=[]
for sqlite_row in rs:
    r=dict(sqlite_row); r['details']=json.loads(r['details'] or '{}')
    rows.append(r)
Path('/root/stock-audit/tool-records.json').write_text(json.dumps(rows,indent=2)+'\n')
