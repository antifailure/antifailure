import json,subprocess,os,re
os.chdir('/work/report-short/engine'); D='internal/report/'
M=[('readiness.go','		if g.expected() {\n			limits += g.n\n			continue\n		}\n','','limits counted as not checked'),
('readiness.go','		if g.kind == gapRoutes {\n			routes = g.one\n			continue\n		}\n','','routes lost'),
('readiness.go','limits += g.n','limits = g.n','limits not summed'),
('readiness.go','	case len(did) > 0:\n		line +=','	case true:\n		line +=','has an answer on an empty run'),
('readiness.go','len(r.warnings()), "warning"','0, "warning"','warnings uncounted'),
('report.go','warns := len(r.warnings())','warns := 0','headline count'),
('report.go','		return "is 1 " + one','		return "are 1 " + one','grammar'),
('gaps.go','missing := r.Declared - len(r.Workflows)','missing := 0','declared'),
('gaps.go','r.findingsAt(LevelWarn, true)...','r.findingsAt(LevelIgnore, true)...','warn level'),
('gaps.go','if c.Skipped != "" {','if false {','chaos'),
('gaps.go','v != nil && v.Unavailable != ""','v != nil && false','masking')]
for f,a,b,name in M:
    src=open(D+f).read()
    if src.count(a)!=1: print('NOT APPLIED',name); continue
    open('/tmp/f2mut.go','w').write(src.replace(a,b)); json.dump({'Replace':{os.path.abspath(D+f):'/tmp/f2mut.go'}},open('/tmp/f2ov.json','w'))
    o=subprocess.run(['go','test','-overlay','/tmp/f2ov.json','./internal/report'],capture_output=True,text=True); out=o.stdout+o.stderr
    t=dict.fromkeys(x.split('/')[0] for x in re.findall(r'--- FAIL: (\S+)',out))
    print(('red' if t else 'NO TEST RAN '+out[-300:]) if o.returncode else 'SURVIVED','|',name,'|',', '.join(t))
os.remove('/tmp/f2mut.go'); os.remove('/tmp/f2ov.json')
