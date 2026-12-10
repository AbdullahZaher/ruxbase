#!/usr/bin/env python3
"""Rebuild the Graphify unified graph from preserved scope graphs and qualified additions."""
import collections, hashlib, html, json, os, re, sys
from pathlib import Path
from urllib.parse import unquote, urlsplit

import networkx as nx
from graphify.detect import detect
from graphify.semantic_cleanup import validate_semantic_fragment
from graphify.cluster import cluster, score_all
from graphify.analyze import god_nodes, surprising_connections, suggest_questions
from graphify.report import generate

ROOT = Path.cwd().resolve()
OUT = ROOT / 'graphify-out'
QUAL = OUT / 'qualification'

def slug(s):
    return re.sub(r'[^a-z0-9]+', '_', str(s).lower()).strip('_')

def scope_tag(rel):
    rel = Path(rel).as_posix().strip('/')
    special = {
        '.github': 'github', '.github/': 'github',
        'THIRD-PARTY-LICENSES': 'third_party_licenses',
        'tests/golden/api': 'tests_golden_api', 'tests/e2e': 'tests_e2e',
        'tests/sdk': 'tests_sdk', 'tests/cmd': 'tests_cmd',
    }
    if rel in special: return special[rel]
    for p, t in [('tests/golden/api/', 'tests_golden_api'), ('tests/e2e/', 'tests_e2e'), ('tests/sdk/', 'tests_sdk'), ('tests/cmd/', 'tests_cmd'), ('THIRD-PARTY-LICENSES/', 'third_party_licenses'), ('.github/', 'github')]:
        if rel.startswith(p): return t
    if not rel or rel == '.': return 'root'
    if '/' in rel: return rel.split('/', 1)[0]
    return 'root' if Path(rel).suffix else slug(rel)

def canonical_source(scope, value):
    if not value: return None
    p = Path(str(value))
    candidates = [p] if p.is_absolute() else [scope / p, ROOT / p]
    for c in candidates:
        try:
            r = c.resolve().relative_to(ROOT).as_posix()
            if (ROOT / r).is_file(): return r
        except (ValueError, OSError): pass
    return str(value).replace('\\', '/')

def category(rel):
    ext = Path(rel).suffix.lower()
    if ext in {'.png','.jpg','.jpeg','.webp','.gif','.bmp','.svg','.ico'}: return 'image'
    if ext in {'.go','.py','.js','.jsx','.ts','.tsx','.css','.scss','.html','.sh','.sql','.json','.yml','.yaml','.toml','.xml','.proto','.mod','.sum'}: return 'code'
    return 'document'

def line_normalize(value, rel):
    if value is None: return None
    text = str(value).strip()
    text = re.sub(r'^lines?\s+', '', text, flags=re.I)
    maxline = None
    try: maxline = len((ROOT / rel).read_text(encoding='utf-8', errors='replace').splitlines())
    except (OSError, UnicodeError): pass
    out=[]
    for part in [x.strip() for x in text.split(',') if x.strip()]:
        m = re.fullmatch(r'(?:L)?(\d+)(?:\s*-\s*(?:L)?(\d+))?', part, re.I)
        if not m: return 'INVALID'
        a=int(m.group(1)); b=int(m.group(2) or a)
        if a < 1 or b < a or (maxline is not None and b > maxline): return 'INVALID'
        out.append(f'L{a}' if a == b else f'L{a}-L{b}')
    return ','.join(out) if out else None

def add_edge(G, edge_keys, s, t, data):
    if s not in G or t not in G or s == t: return False
    rel=data.get('relation','related_to')
    k=(s,t,rel,data.get('source_file'),data.get('source_location'))
    if k in edge_keys: return False
    edge_keys.add(k)
    # Graphify's canonical format is a simple graph. Preserve additional independent
    # provenance records as a stable list rather than silently replacing an edge.
    record={k:v for k,v in data.items()}
    record['_evidence_source']=s; record['_evidence_target']=t
    if G.has_edge(s,t):
        old=G.edges[s,t]
        records=old.setdefault('evidence_records', [{k:v for k,v in old.items() if k != 'evidence_records'}])
        if not records[0].get('_evidence_source'):
            records[0]['_evidence_source']=old.get('_evidence_source',s)
            records[0]['_evidence_target']=old.get('_evidence_target',t)
        if record not in records: records.append(record)
        return True
    data=dict(data); data['_evidence_source']=s; data['_evidence_target']=t
    G.add_edge(s,t,**data)
    return True

# Detect once; these paths are the only allowed inventory sources (Graphify handles sensitive exclusions).
detection = detect(ROOT)
raw_files = detection.get('files', {})
eligible = sorted({Path(p).resolve().relative_to(ROOT).as_posix() for group in raw_files.values() for p in group})
eligible_set=set(eligible)
sensitive_paths=sorted({Path(p).resolve().relative_to(ROOT).as_posix() for p in detection.get('skipped_sensitive',[])},key=len,reverse=True)
def redact_sensitive_text(value):
    if not isinstance(value,str): return value
    redacted=value
    for sensitive_path in sensitive_paths: redacted=redacted.replace(sensitive_path,'[excluded sensitive path]')
    return redacted
sensitive_label_redactions=0
sensitive_link_target_redactions=0
G=nx.Graph(); edge_keys=set(); path_file_nodes={}; local_maps={}; structural_sources=set()
stale_scope_nodes=0; stale_scope_edges=0

# Reconstruct every nonempty, preserved scope graph; generated qualification files are not input scopes.
for gp in sorted(ROOT.rglob('graphify-out/graph.json')):
    if gp == OUT/'graph.json' or 'qualification' in gp.parts or gp.is_relative_to(OUT): continue
    scope=gp.parent.parent.resolve()
    if scope == ROOT: continue
    tag=scope_tag(scope.relative_to(ROOT).as_posix())
    try: data=json.loads(gp.read_text())
    except Exception as e: print('skip unreadable graph',gp,e); continue
    nodes=data.get('nodes',[]); links=data.get('links',data.get('edges',[]))
    if not nodes: continue
    mapping={}
    for n0 in nodes:
        n=dict(n0); old=str(n.get('id',''))
        rel=canonical_source(scope,n.get('source_file'))
        if not rel or rel not in eligible_set:
            mapping[old]=None; stale_scope_nodes+=1; continue
        n['source_file']=rel; structural_sources.add(rel)
        lid=str(n.get('local_id') or old.split('::')[-1])
        nid=f'{tag}::{lid}'
        mapping[old]=nid
        n['id']=nid; n['local_id']=lid; n['repo']=tag
        if nid in G:
            # Same scoped graph identity should be unique; retain provenance as a finding.
            G.nodes[nid].setdefault('graphify_duplicate_source_records',[]).append(n)
        else: G.add_node(nid,**n)
        if rel and n.get('label') == Path(rel).name and n.get('file_type') in ('code','document','image'):
            path_file_nodes.setdefault(rel,[]).append(nid)
    local_maps[str(gp)]=mapping
    for e0 in links:
        e=dict(e0); s=mapping.get(str(e.get('source'))); t=mapping.get(str(e.get('target')))
        if not s or not t: stale_scope_edges+=1; continue
        rel=canonical_source(scope,e.get('source_file'))
        if not rel or rel not in eligible_set: stale_scope_edges+=1; continue
        e['source_file']=rel
        add_edge(G,edge_keys,s,t,e)

# Merge the corrected extraction for previously missing code files.
extra_path=QUAL/'unrepresented-code-extraction.json'
extra=json.loads(extra_path.read_text())
for n0 in extra.get('nodes',[]):
    n=dict(n0); rel=n.get('source_file')
    if rel not in eligible_set: continue
    tag=scope_tag(rel); lid=str(n.get('id',''))
    nid=f'{tag}::{lid}'; n.update(id=nid,local_id=lid,repo=tag)
    if nid not in G: G.add_node(nid,**n)
    if n.get('label') == Path(rel).name and n.get('file_type') in ('code','document','image'):
        path_file_nodes.setdefault(rel,[]).append(nid)
for e0 in extra.get('edges',[]):
    e=dict(e0); rel=e.get('source_file');
    if rel not in eligible_set: continue
    tag=scope_tag(rel); s=f'{tag}::{e.get("source")}'; t=f'{tag}::{e.get("target")}'
    add_edge(G,edge_keys,s,t,e)

# Merge validated semantic chunks. IDs are re-keyed by canonical source path to prevent collisions.
sem_files=sorted(list((OUT/'semantic/chunks').glob('chunk-*.json'))+list((OUT/'semantic/retries').glob('retry-*.json'))+list((OUT/'semantic/domain-chunks').glob('domain-*.json'))+[OUT/'semantic/image-construction-grid.json'])
sem_id_maps={}; semantic_sources=set(); semantic_bad=[]; semantic_ambiguous=[]; semantic_added_nodes=0; semantic_added_edges=0
for fp in sem_files:
    frag=json.loads(fp.read_text())
    errors=validate_semantic_fragment(frag)
    if errors: semantic_bad.append({'fragment':str(fp.relative_to(ROOT)),'errors':errors}); continue
    by_old=collections.defaultdict(list); canonical_by_object={}
    for n0 in frag.get('nodes',[]):
        n=dict(n0); src=n.get('source_file')
        if src not in eligible_set:
            semantic_bad.append({'fragment':str(fp.relative_to(ROOT)),'source':src}); continue
        semantic_sources.add(src)
        loc=line_normalize(n.get('source_location'),src)
        if loc=='INVALID':
            semantic_bad.append({'fragment':str(fp.relative_to(ROOT)),'invalid_location':[src,n.get('source_location')]}); continue
        n['source_location']=loc
        tag=scope_tag(src); stem=Path(src).stem; parent=Path(src).parent.name
        ent=slug(n.get('label') or n.get('id'))[:56] or slug(n.get('id'))[:56]
        base=slug(f'{parent}_{stem}_{ent}')[:110]
        lid=f'sem_{base}'
        # Keep same-file, same-label entities distinct only where the original IDs differ.
        gid=f'{tag}::{lid}'
        if gid in G:
            lid=f'{lid}_{slug(n.get("id"))[:18]}'; gid=f'{tag}::{lid}'
        n.update(id=gid,local_id=lid,repo=tag)
        by_old[str(n0.get('id'))].append((src,gid,n))
        canonical_by_object[id(n0)]=gid
        if gid not in G: G.add_node(gid,**n); semantic_added_nodes+=1
    # Explicitly add edges only when their endpoints resolve uniquely; same-document duplicate IDs resolve by source.
    for e0 in frag.get('edges',[]):
        e=dict(e0); src=e.get('source_file')
        if src not in eligible_set: continue
        loc=line_normalize(e.get('source_location'),src)
        if loc=='INVALID': semantic_bad.append({'fragment':str(fp.relative_to(ROOT)),'invalid_edge_location':[src,e.get('source_location')]}); continue
        def resolve(old, prefer_source=False):
            c=by_old.get(str(old),[])
            if len(c)==1:return c[0][1]
            same=[x for x in c if x[0]==src]
            if len(same)==1:return same[0][1]
            return None
        s=resolve(e.get('source'),True); t=resolve(e.get('target'))
        if not s or not t:
            semantic_ambiguous.append({'fragment':str(fp.relative_to(ROOT)),'source_file':src,'source':e.get('source'),'target':e.get('target'),'reason':'ambiguous_or_missing_endpoint'}); continue
        if s == t:
            semantic_ambiguous.append({'fragment':str(fp.relative_to(ROOT)),'source_file':src,'source':e.get('source'),'target':e.get('target'),'reason':'self_relationship_discarded'}); continue
        e.update(source_file=src,source_location=loc)
        if add_edge(G,edge_keys,s,t,e): semantic_added_edges+=1
    for h0 in frag.get('hyperedges',[]):
        # No validated semantic fragment currently contains hyperedges; preserve only fully resolvable ones.
        members=[resolve(mid) for mid in h0.get('members',[])]
        if members and all(members):
            G.graph.setdefault('hyperedges',[]).append(dict(h0,members=members))

# Add internal Go package imports and test relationships generated from `go list` plus source import lines.
pkgdata=json.loads((QUAL/'go-package-relationships.json').read_text()); alias_map={}
for n0 in pkgdata.get('nodes',[]):
    n=dict(n0); rel=n.get('source_file')
    if rel not in eligible_set: continue
    if n.get('graphify_test_file_alias'):
        candidates=path_file_nodes.get(rel,[])
        preferred=[x for x in candidates if G.nodes[x].get('label')==n.get('label')]
        alias_map[n['id']]=(preferred or candidates or [n['id']])[0]
        if alias_map[n['id']] == n['id']:
            G.add_node(n['id'],**n); path_file_nodes.setdefault(rel,[]).append(n['id'])
        continue
    if n['id'] not in G: G.add_node(n['id'],**n)
for e0 in pkgdata.get('edges',[]):
    e=dict(e0); s=alias_map.get(e['source'],e['source']); t=alias_map.get(e['target'],e['target'])
    add_edge(G,edge_keys,s,t,e)

# Ensure every eligible file has exactly one canonical file-level representative.
file_node_for={}
for rel in eligible:
    candidates=path_file_nodes.get(rel,[])
    candidates=[x for x in candidates if x in G and G.nodes[x].get('source_file')==rel and G.nodes[x].get('label')==Path(rel).name]
    if candidates:
        file_node_for[rel]=sorted(candidates)[0]
        continue
    tag=scope_tag(rel); fid=f'{tag}::file_{hashlib.sha256(rel.encode()).hexdigest()[:16]}'
    G.add_node(fid,id=fid,local_id=fid.split('::',1)[1],repo=tag,label=Path(rel).name,file_type=category(rel),source_file=rel,source_location=None,graphify_inventory_file_node=True)
    file_node_for[rel]=fid
# Connect inventoried files to extracted concepts/symbols from the same file using explicit containment provenance.
for rel,fid in file_node_for.items():
    for nid,nd in list(G.nodes(data=True)):
        if nid != fid and nd.get('source_file') == rel:
            add_edge(G,edge_keys,fid,nid,{'relation':'contains','confidence':'EXTRACTED','confidence_score':1.0,'source_file':rel,'source_location':nd.get('source_location'),'weight':1.0})

# Extract literal local Markdown/HTML hyperlinks as file-to-file references; do not infer target paths.
link_pattern=re.compile(r'\[[^\]]*\]\(([^)]+)\)')
html_pattern=re.compile(r'\bhref\s*=\s*["\']([^"\']+)["\']',re.I)
local_link_counts=collections.Counter(); unresolved_links=[]
for rel in eligible:
    if Path(rel).suffix.lower() not in {'.md','.markdown','.html','.htm'}: continue
    try: lines=(ROOT/rel).read_text(encoding='utf-8',errors='replace').splitlines()
    except OSError: continue
    for lineno,line in enumerate(lines,1):
        targets=[m.group(1).strip().strip('<>') for m in link_pattern.finditer(line)]
        targets += [m.group(1).strip() for m in html_pattern.finditer(line)]
        for raw in targets:
            target=unquote(raw.split('#',1)[0].split('?',1)[0]).strip()
            if not target or target.startswith(('http:','https:','mailto:','tel:','data:','javascript:')): continue
            candidates=[]
            if target.startswith('/ruxbase/'):
                suffix=target[len('/ruxbase/'):]
                candidates += [ROOT/'docs/public'/suffix, ROOT/'website/src/content/docs'/suffix, ROOT/'docs'/suffix, ROOT/suffix]
            elif target.startswith('/'):
                candidates.append(ROOT/target.lstrip('/'))
            else:
                candidates += [((ROOT/rel).parent/target), ROOT/target]
            found=[]
            for candidate in candidates:
                try: dst=candidate.resolve().relative_to(ROOT).as_posix()
                except ValueError: continue
                if dst in eligible_set: found.append(dst)
            if not found and Path(target).suffix:
                matches=[p for p in eligible if Path(p).name==Path(target).name]
                if len(matches)==1: found=matches
            found=sorted(set(found))
            if not found:
                if Path(target).suffix: unresolved_links.append({'source_file':rel,'line':lineno,'target':raw})
                continue
            if len(found)>1:
                direct=[]
                for candidate in candidates:
                    try: dst=candidate.resolve().relative_to(ROOT).as_posix()
                    except ValueError: continue
                    if dst in found: direct.append(dst)
                found=sorted(set(direct))
            if len(found)!=1:
                unresolved_links.append({'source_file':rel,'line':lineno,'target':raw,'reason':'multiple_eligible_target_candidates','candidates':found})
                continue
            dst=found[0]
            add_edge(G,edge_keys,file_node_for[rel],file_node_for[dst],{'relation':'references','confidence':'EXTRACTED','confidence_score':1.0,'source_file':rel,'source_location':f'L{lineno}','weight':1.0})
            local_link_counts['references']+=1

# Integrity and coverage summary, source-level graph structures.
node_ids=list(G.nodes); duplicate_ids=len(node_ids)-len(set(node_ids)); dangling=[(u,v) for u,v in G.edges if u not in G or v not in G]
path_nodes=collections.defaultdict(set)
for nid,d in G.nodes(data=True):
    if d.get('source_file') in eligible_set:path_nodes[d['source_file']].add(nid)
represented=set(path_nodes); missing=sorted(eligible_set-represented)
relations=collections.Counter()
for u,v,d in G.edges(data=True):
    rel=d.get('relation','related_to')
    relations[rel]+=1
    for extra in d.get('evidence_records',[]): relations[extra.get('relation','related_to')]+=1
cross=collections.Counter()
for u,v,d in G.edges(data=True):
    if G.nodes[u].get('repo') != G.nodes[v].get('repo'): cross[d.get('relation','related_to')]+=1
    for extra in d.get('evidence_records',[]):
        if G.nodes[u].get('repo') != G.nodes[v].get('repo'):cross[extra.get('relation','related_to')]+=1

# Attach component/degree metadata expected by Graphify reports.
comms=cluster(G); comm_map=comms
for cid,members in comms.items():
    for node in members:
        if node in G: G.nodes[node]['community']=cid
cohesion=score_all(G,comm_map)
labels={}
stop={'new','test','tests','file','files','app','get','set','create','update','delete','handler','manager','error','type','data','config','core','api','package','code','document'}
for cid,members in comms.items():
    scopes=collections.Counter(G.nodes[n].get('repo','unknown') for n in members)
    top_scope=scopes.most_common(1)[0][0] if scopes else 'repository'
    words=collections.Counter()
    for n in members:
        label=str(G.nodes[n].get('label',''))
        for w in re.findall(r'[A-Za-z][A-Za-z0-9_-]{2,}',label.lower()):
            if w not in stop and not w.isdigit():words[w]+=1
    terms=[w for w,c in words.most_common(3)]
    labels[cid]=(top_scope+': '+', '.join(terms)) if terms else top_scope+': repository artifacts'
for n in G.nodes:
    G.nodes[n]['degree']=G.degree(n)
# Redact excluded paths if an eligible source mentions one in a display label. Keep path provenance fields unchanged.
for _,attrs in G.nodes(data=True):
    for key in ('label','norm_label'):
        if key in attrs:
            updated=redact_sensitive_text(attrs[key])
            if updated!=attrs[key]: sensitive_label_redactions+=1;attrs[key]=updated
for record in unresolved_links:
    if 'target' in record:
        updated=redact_sensitive_text(record['target'])
        if updated!=record['target']: sensitive_link_target_redactions+=1
        record['target']=updated
G.graph.update({'graphify_version':'0.8.20','repository_root':'.','eligible_file_count':len(eligible),'sensitive_exclusion_count':len(sensitive_paths),'source_commit':subprocess_commit() if False else ''})

# Graphify JSON export and report artifacts.
export_nodes=[]
for nid,d in G.nodes(data=True): export_nodes.append(dict(d,id=nid))
export_links=[]
for u,v,d in G.edges(data=True): export_links.append(dict(d,source=u,target=v))
export={'directed':False,'multigraph':False,'graph':dict(G.graph),'nodes':export_nodes,'links':export_links}
(OUT/'graph.json').write_text(json.dumps(export,indent=2,ensure_ascii=False),encoding='utf-8')
(OUT/'.graphify_labels.json').write_text(json.dumps({str(k):v for k,v in labels.items()},indent=2,ensure_ascii=False),encoding='utf-8')
(OUT/'.graphify_analysis.json').write_text(json.dumps({'communities':{str(k):v for k,v in comms.items()},'labels':{str(k):v for k,v in labels.items()}},indent=2,ensure_ascii=False),encoding='utf-8')
report=generate(G,comm_map,cohesion,labels,god_nodes(G),surprising_connections(G),detection,{},str(ROOT),suggest_questions(G,comm_map,labels))
(OUT/'GRAPH_REPORT.md').write_text(report,encoding='utf-8')
print(json.dumps({'eligible_files':len(eligible),'represented_unique_files':len(represented),'missing_file_paths':missing[:20],'missing_count':len(missing),'graph_nodes':G.number_of_nodes(),'graph_edges':G.number_of_edges(),'scope_graph_sources':len(structural_sources),'stale_scope_nodes_removed':stale_scope_nodes,'stale_scope_edges_removed':stale_scope_edges,'semantic_fragments':len(sem_files),'semantic_sources':len(semantic_sources),'semantic_added_nodes':semantic_added_nodes,'semantic_added_edges':semantic_added_edges,'semantic_invalid':semantic_bad[:20],'semantic_invalid_count':len(semantic_bad),'semantic_ambiguous_edges':len(semantic_ambiguous),'sensitive_label_redactions':sensitive_label_redactions,'sensitive_link_target_redactions':sensitive_link_target_redactions,'package_graph_nodes':len(pkgdata.get('nodes',[])),'package_graph_edges':len(pkgdata.get('edges',[])),'local_markdown_html_references':local_link_counts['references'],'unresolved_file_like_links':len(unresolved_links),'cross_scope_edges_by_relation':dict(cross),'relation_counts':dict(relations),'community_count':len(comms),'duplicate_node_ids':duplicate_ids,'dangling_edges':len(dangling)},indent=2,ensure_ascii=False))
(QUAL/'semantic-ambiguous-edges.json').write_text(json.dumps(semantic_ambiguous,indent=2),encoding='utf-8')
(QUAL/'unresolved-local-links.json').write_text(json.dumps(unresolved_links,indent=2),encoding='utf-8')
(QUAL/'link-resolution-summary.json').write_text(json.dumps({'resolved_literal_links':local_link_counts['references'],'unresolved_file_like_links':len(unresolved_links)},indent=2)+'\n',encoding='utf-8')
(QUAL/'final-integrity.json').write_text(json.dumps({'eligible_files':len(eligible),'sensitive_excluded_count':len(sensitive_paths),'sensitive_label_redactions':sensitive_label_redactions,'sensitive_link_target_redactions':sensitive_link_target_redactions,'represented_unique_files':len(represented),'missing_files':missing,'nodes':G.number_of_nodes(),'edges':G.number_of_edges(),'duplicate_node_ids':duplicate_ids,'dangling_edges':len(dangling),'semantic_invalid':semantic_bad,'semantic_ambiguous_edges':semantic_ambiguous,'cross_scope_edges_by_relation':dict(cross),'relation_counts':dict(relations)},indent=2,ensure_ascii=False),encoding='utf-8')

# Helper deliberately resolves HEAD metadata only when the script is extended to record it.
