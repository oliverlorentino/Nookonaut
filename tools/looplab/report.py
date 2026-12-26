import base64,json,os
from pathlib import Path
from grade import grade, floor

lab=Path(os.environ['LAB'])
cases=json.loads((lab/'results.json').read_text())
grade(cases)
images={v['file'] for c in cases for v in c['views']}
data=dict(cases=cases,floor=floor,images={i:base64.b64encode((lab/'views'/i).read_bytes()).decode() for i in sorted(images)})
template=Path(__file__).with_name("report.html").read_text()
(lab/'report.html').write_text(template.replace('__DATA__',json.dumps(data,ensure_ascii=False).replace('<',r'\u003c')))
print('verified',sum(all(c['checks'].values()) for c in cases),'/',len(cases))
