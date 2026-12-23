# Breaks one line at a time in a COPY of the runner, and says which test noticed.
import subprocess,shutil,sys,os,re
SRC=os.path.abspath('runner'); DST='/tmp/m2mut/runner'
shutil.rmtree(os.path.dirname(DST),ignore_errors=True); os.makedirs(os.path.dirname(DST))
subprocess.run(['cp','-R',SRC,DST],check=True)
D='src/ui-native/'
M=[
('png filter 4','pixels.ts','filter === 4 ? paeth(left, up, corner)','filter === 4 ? left'),
('contrast ignores shape','pixels.ts','if (Math.abs(image.height / scale - window.height) > 0.05 * window.height) return undefined;',''),
('changed ignores top','pixels.ts','const from = Math.round(top * a.width / window.width) * a.width * 4;','const from = 0;'),
('backend error reaches env','backend.ts',"if (now === 'error') {","if (false) {"),
('backend cut passes','backend.ts',"if (now === 'cut') {","if (false) {"),
('backend not slow','backend.ts',"if (now !== 'held' || mode !== 'held') { send(); return; }","send(); return;"),
('backend host kept','backend.ts','({ ...h, host: to.host })','({ ...h })'),
('backend location','backend.ts','if (headers.location?.startsWith(to.origin))','if (false)'),
('backend base twice','backend.ts','url: url + base','url'),
('switch pressed on row','tree.ts','const at = rect(knob ?? e);','const at = rect(e);'),
('keyboard kept','tree.ts',"!(c.tag === 'XCUIElementTypeWindow' && holdsKeys(c))",'true'),
('placeholder is a value','tree.ts',"typed && raw === hint ? '' : raw",'raw'),
('numbers make a place','tree.ts',"t.replace(/\\d+/g, '#')",'t'),
('identifier is a name','tree.ts',"...(id && !label && !(typed && hint) ? { onlyIdentifier: true } : {}),",''),
('secret not marked','tree.ts',"...(kind === 'SecureTextField' ? { secret: true } : {}),",''),
('under a bar judged','judge.ts','return !bars.some(','return true || !bars.some('),
('under a sheet judged','judge.ts','if (front(s) !== s.root) return [];',''),
('drawn list opened','electron.ts',"p?.choice ? 'choice' :",''),
('electron secret','electron.ts',"...(p?.secret ? { secret: true } : {}), ",''),
('asset names pass','judge.ts',": ASSET.test(c.name) ?",": false ?"),
('no unnamed','judge.ts',"const why = !c.name ? 'has no name' :","const why = false ? 'has no name' :"),
('refresh is dead','judge.ts','(?:refresh|','(?:zzz|'),
('leaks swift','judge.ts','?? SWIFT.exec(line)?.[0]',''),
('server error silent','judge.ts',"const bad = o.calls.find((c) => (c.status ?? 0) >= 500);","const bad = undefined as { method: string; path: string; status?: number } | undefined;"),
('error screen silent','judge.ts','if (o.secretForm || !saysFailure(o.lines)) return undefined;','return undefined;'),
('spin on failure silent','judge.ts',"if (loading) return seen('stuck_loading', `When","if (false) return seen('stuck_loading', `When"),
('false empty silent','judge.ts',"if (saysEmpty(fresh)) return","if (false) return"),
('silent load','judge.ts','if (gone.length >= Math.max(1, had.length / 2))','if (false)'),
('told is not told','judge.ts',"if (seenLines.some((l) => saysFailure(l) && !always.includes(l))) return undefined;",""),
('lies silent','judge.ts',"if (saysSuccess(o.lines)) return","if (false) return"),
('spin on send silent','judge.ts',"if (o.loading) return","if (false) return"),
('quiet send silent','judge.ts',"  return seen('silent_failure', `When ${o.how}, pressing","  if (o.how) return undefined;\n  return seen('silent_failure', `When ${o.how}, pressing"),
('told send flagged','judge.ts',"  if (saysFailure(o.lines)) return undefined;\n  if (saysSuccess","  if (saysSuccess"),
('secret counted as lost','judge.ts','!f.node.secret && (f.node.value','(f.node.value'),
('lost silent','judge.ts',"if (!now || (now.node.value ?? '') === f.node.value) return [];","return [];"),
('off screen where it scrolls','judge.ts','there.node.scrolls || there.parents.some((p) => p.scrolls) || ',''),
('off screen silent','judge.ts','within(now, there.node) !== false) return [];','true) return [];'),
('loading not seen','bench.ts','const loading = spinning(next) || saysLoading(words(next));','const loading = false;'),
('slow is stuck','bench.ts','stuckMs: 15_000','stuckMs: 5_000'),
('life not asked','bench.ts',"if (life === 'gone' || life === 'home') throw","if (false) throw"),
('time never ends','bench.ts','if (this.clock.now() > this.#until) throw new OutOfTime();',''),
('fell is nothing','inspect.ts',"if (!(e instanceof Fallen)) return undefined;","return undefined;"),
('seen once is enough','inspect.ts',"const second = first.some((s) => s.severity === 'defect') ? await once() : first;","const second = first;"),
('empty press judged dead','inspect.ts',"isForm && kind === 'press' ?","false ?"),
('mute form silent','inspect.ts','if (empty.dead && !full.dead) found.push','if (false) found.push'),
('tip is missed','inspect.ts','const fresh = newLines(words(before)','moved = false as boolean; const fresh = newLines(words(before)'),
('copy is dead','inspect.ts','&& heard.length === 0) {',') {'),
('request is dead','inspect.ts','&& asked.length === 0 && heard',' && heard'),
('dead silent','inspect.ts',"        out.push(seen('dead_control'","        if (false) out.push(seen('dead_control'"),
('late leaving missed','inspect.ts',"    if (await bench.where(after, to.screen) === 'away') return { found: [], away: true };\n    const heard","    const heard"),
('stuck press silent','inspect.ts',"if (to.loading) out.push(","if (false) out.push("),
('selected pressed','inspect.ts','if (c.node.selected || (bar','if ((bar'),
('push off silent','inspect.ts',"add(off);",""),
('dark faint silent','inspect.ts',"if (l.look === 'dark') add(","if (false) add("),
('large text not put back','inspect.ts',"finally { await app.look('normal'); }\n        if","finally { }\n        if"),
('large cut silent','inspect.ts',"if (l.look === 'large_text' && cut)","if (false && cut)"),
('own name cut silent','inspect.ts','(cut ?? []).filter((c) => own.has(c.name))','(cut ?? []).filter((c) => false && own.has(c.name))'),
('typed under looks','inspect.ts',"const gone = lost(typed, to.screen, l.because);","const gone: Seen[] = [];"),
('typed after mistake','inspect.ts',"return lost(typed, to.screen, 'one field was left empty');","return [];"),
('typed after failure','inspect.ts',", ...lost(typed, to.screen, `it could not be sent because ${how}`)",""),
('twice silent','inspect.ts',"return hit ? [","return false && hit ? ["),
('same key counted','inspect.ts','isWrite(c) && !c.once','isWrite(c)'),
('local twice silent','inspect.ts','>= 2 * one) return [','>= 2 * one && false) return ['),
('line is a place','tree.ts',"c.role !== 'cell' && c.role !== 'row' && !c.node.covered)","!c.node.covered)"),
('refused form is an error','judge.ts',"(o.form && saysRefusedOnly(o.lines))","false"),
('sign in is a dead end','inspect.ts','const empty = !SIGNS_IN.test(entered.name) && ','const empty = '),
('row is dead','inspect.ts',"if (step.role === 'cell' || step.role === 'row') return { found: out, to };",""),
('no sign silent','inspect.ts','for (const w of waited) found.push','for (const w of [] as Seen[]) found.push'),
('retry not tried','inspect.ts',"if (!retry || !saysFailure(words(s.screen))) return [];","return [];"),
('way back silent','inspect.ts',"return samePlace(to.screen, state.screen) ? [","return false ? ["),
('gesture not tried','inspect.ts',"await app.back(); const life","const life"),
('one way start judged','inspect.ts',"const oneWay = entered.kind === 'send' || SIGNS_IN.test(entered.name);","const oneWay = false;"),
('unfinished passes','inspect.ts',"blocked || unfinished.length > 0 ? 'blocked'","blocked ? 'blocked'"),
('left out unsaid','inspect.ts',"leftOut.length > 0 ? say(","false ? say("),
('refused unsaid','inspect.ts',"refused: [...bench.refused].map(say)","refused: []"),
('secrets leave','inspect.ts',"const say = (t: string) => hideCut(","const say = (t: string) => t || hideCut("),
('never asked unsaid','inspect.ts',"if (backend && backend.calls().length === 0)","if (false)"),
('early empty silent','judge.ts',"if (empty) return [seen('false_empty', `While","if (false) return [seen('false_empty', `While"),
('early loading said','judge.ts','saysLoading(words(now)) || saysFailure(fresh.join',' saysFailure(fresh.join'),
('early silent','judge.ts',"return gone.length >= Math.max(1, had.length / 2) ? [seen('no_feedback'","return false ? [seen('no_feedback'"),
('current page is dead','inspect.ts',"went.has(f.s.control ?? '')","false"),
('anything led to is alive','inspect.ts',"went.has(f.s.control ?? '')","true"),
('lost is only missing','inspect.ts',"          unfinished.push(`${name} (${why(e)})`);","          if (e instanceof Lost) missing.add(name); else unfinished.push(`${name} (${why(e)})`);"),
('calling off is pressed','safe.ts',"/^(?:yes )?cancel (?!and","/^(?:yes )?zzz (?!and"),
('button in a field sends','judge.ts',' && !inside(c, FIELD)',''),
('gate open','bench.ts',"    if (!this.may(at, on)) throw new Refused(`\"${at.name}\" is left alone`);",""),
('gate does not write','bench.ts',"if (why) this.refused.add(","if (false) this.refused.add("),
('unknown is pressed','safe.ts',"known.length > 0 ? undefined : 'nothing says that it is safe'","undefined"),
('harm not asked','safe.ts',"  if (bad) return bad;",""),
('identifier not asked','safe.ts'," ?? harm(c.node.identifier ?? '')",""),
('camel not split','safe.ts',".replace(/([a-z0-9])([A-Z])/g, '$1 $2')",""),
('btn not dropped','safe.ts',".filter((w) => !/^(?:btn|button|ic|icon|img|image)$/.test(w))",""),
('screen not asked','safe.ts',"  for (const line of [...heads,","  if (how) return undefined;\n  for (const line of [...heads,"),
('silent not asked','safe.ts',"AGREE.test(text) || silent)","AGREE.test(text))"),
('again not asked wider','safe.ts',"how === 'again' &&","false &&"),
('undone not read','safe.ts',"return 'it cannot be taken back';\n    // A price","{}\n    // A price"),
('payment noun','safe.ts',"\\w+ payment","\\w+ zzz"),
('secrets kept on reading','bench.ts',"c = this.#say(t); seen","c = t; seen"),
('second line gone','inspect.ts',"hideCut(scrubReported(t.replace(","((x: string, _s: readonly string[]) => x)(scrubReported(t.replace("),
('address encoded first','inspect.ts&&&bench.ts',"encodeURIComponent(say(f.at))&&&c = this.#say(t); seen","encodeURIComponent(f.at)&&&c = t; seen"),
('leaving reads as silence','bench.ts',"if (await this.alive(after) === 'away') throw new Away(after);","await this.alive(after);"),
('port is not an owner','whose.ts',"`${u.protocol}//${u.host}`","`${u.protocol}//${u.hostname}`"),
('folder is not asked','whose.ts',"home !== undefined && at.startsWith(home)","true"),
('web page is ours','tree.ts',"...(web ? { foreign: true } : {}),",""),
('covered is pressed','tree.ts',"{ covered: true }","{ }"),
('a list does not clip','tree.ts',"SCROLLS.test(kind) && at ? overlap(at, up.within) : up.within","up.within"),
('web page not away','bench.ts',"life === 'front' && elsewhere(s) ? 'away' : life","life"),
('part not looked at','inspect.ts',"return lost(typed, now, 'looking at another part of the form');","return [];"),
('comma not tried','bench.ts',"odd ? '12,50' : ","" ),
('turned empty silent','inspect.ts',"if (off.length === 0 && named","if (false && named"),
('made thing not opened','inspect.ts',"if (made && bench.may(made, at.screen))","if (false)"),
('choice not made','bench.ts',".slice(0, 2)) now = await this.#choose(now, c);",".slice(0, 0)) now = await this.#choose(now, c);"),
('a press keeps the standing','bench.ts',"    this.standing = undefined;\n    try { await this.#acts","    try { await this.#acts"),
('rows all pressed','tree.ts',"|| many) return",") return"),
]
only=sys.argv[1:]
CMD='node --experimental-strip-types --no-warnings --test test/ui_native.test.ts test/ui_native_parts.test.ts'
r=subprocess.run(CMD,shell=True,cwd=DST,capture_output=True,text=True)
if r.returncode: print('NOT GREEN BEFORE ANYTHING WAS BROKEN, so nothing is proven'); sys.exit(1)
bad=0
for name,f,a,b in M:
    if only and name not in only: continue
    ps=[f'{DST}/{D}{x}' for x in f.split('&&&')]; olds=[open(p).read() for p in ps]; A=a.split('&&&') if '&&&' in f else [a]; B=b.split('&&&') if '&&&' in f else [b]
    if any(x not in o for x,o in zip(A,olds)): print('NOT APPLIED',name); bad+=1; continue
    for p,o,x,y in zip(ps,olds,A,B): open(p,'w').write(o.replace(x,y,1))
    r=subprocess.run('node --experimental-strip-types --no-warnings --test test/ui_native.test.ts test/ui_native_parts.test.ts',shell=True,cwd=DST,capture_output=True,text=True,timeout=200)
    for p,o in zip(ps,olds): open(p,'w').write(o)
    t=r.stdout.split('failing tests:')[0]; k=re.findall(r'^✖ (.*?) \(',t,re.M)
    built='SyntaxError' not in r.stdout+r.stderr
    n=int((re.findall(r'^ℹ tests (\d+)',r.stdout,re.M) or ['0'])[0])
    if not built or n<60: print('DID NOT BUILD',name); bad+=1
    elif k: print(f'caught    {name}: {len(k)}, {k[0]}')
    else: print('SURVIVED ',name); bad+=1
print('not good:',bad,'of',len(M))
shutil.rmtree(os.path.dirname(DST))
