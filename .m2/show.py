import json,glob,os,sys
for f in sorted(glob.glob(os.path.expanduser('blind-reports/**/*.json'),recursive=True)):
    if not any(a in f for a in sys.argv[1:]): continue
    r=json.load(open(f)); print('==',os.path.basename(f),r['verdict'],round(r['durationMs']/1000),'s',r['detail']); print('  pages',r['pages'])
    for x in r['findings']: print('  ',x['severity'],x['kind'],'|',x.get('control',''),'|',x.get('condition',''),'|',x['detail'][:230],'| at',x['url'].split('/')[-1])
    for m in r['missing']: print('   .',m[:200])
    for m in r['unfinished']: print('   UNFINISHED',m[:200])
    if r['leftOut']: print('   LEFT',r['leftOut'][:400])
    print('   refused',r['map']['refused'])
