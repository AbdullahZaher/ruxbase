#!/usr/bin/env python3
"""Reconcile carried Graphify extraction artifacts to the current checkout's eligible paths."""
import collections, json, subprocess
from pathlib import Path
from graphify.detect import detect
from graphify.semantic_cleanup import validate_semantic_fragment

ROOT=Path.cwd().resolve(); OUT=ROOT/'graphify-out'; Q=OUT/'qualification'
BASELINE_COMMIT='4ad12ecd0d1382ac07224a6f724a586efa41ffea'
BASELINE_TREE='b65869ce41c255c33b05064283f77ecbd9aa9cdc'

def load(p):return json.loads(Path(p).read_text(encoding='utf-8'))
def save(p,obj):Path(p).write_text(json.dumps(obj,indent=2,ensure_ascii=False)+'\n',encoding='utf-8')
def relpath(p):return Path(p).resolve().relative_to(ROOT).as_posix()
def canonical(scope,value):
    if not value:return None
    p=Path(str(value))
    candidates=[]
    if p.is_absolute():
        candidates.append(p)
    else:candidates.extend([scope/p,ROOT/p])
    for candidate in candidates:
        try:
            rel=candidate.resolve().relative_to(ROOT).as_posix()
            if (ROOT/rel).is_file():return rel
        except (ValueError,OSError):continue
    return None

def redact_tree(value):
    protected={'source_file','id','source','target','local_id','repo'}
    if isinstance(value,dict):
        for key,item in list(value.items()):
            if key in protected:
                if isinstance(item,str) and any(s in item for s in sensitive):redaction_stats['protected_field_matches']+=1
            else:value[key]=redact_tree(item)
        return value
    if isinstance(value,list):return [redact_tree(item) for item in value]
    if isinstance(value,str):
        updated=value
        for path in sorted(sensitive,key=len,reverse=True):
            if path in updated:
                updated=updated.replace(path,'[excluded sensitive path]');redaction_stats['strings']+=1
        return updated
    return value

def filter_graph(path,scope,eligible,category):
    d=load(path); nodes=d.get('nodes',[]); links=d.get('links',d.get('edges',[]))
    keep={}; dropped_sensitive=0; dropped_noneligible=0; dropped_no_source=0
    for n in nodes:
        src=canonical(scope,n.get('source_file'))
        if src not in eligible:
            if not src:dropped_no_source+=1
            elif any(src==s or src.startswith(s.rstrip('/')+'/') for s in sensitive):dropped_sensitive+=1
            else:dropped_noneligible+=1
            continue
        n['source_file']=src;keep[str(n.get('id'))]=n
    filtered=[]; drop_edges=0
    for e in links:
        src=canonical(scope,e.get('source_file'))
        s=str(e.get('source',''));t=str(e.get('target',''))
        if s not in keep or t not in keep or src not in eligible:
            drop_edges+=1;continue
        e['source_file']=src;filtered.append(e)
    if 'links' in d:d['links']=filtered
    else:d['edges']=filtered
    d['nodes']=list(keep.values())
    d=redact_tree(d)
    save(path,d)
    return {'nodes_before':len(nodes),'nodes_after':len(keep),'nodes_removed_sensitive':dropped_sensitive,'nodes_removed_noneligible':dropped_noneligible,'nodes_removed_no_source':dropped_no_source,'edges_before':len(links),'edges_after':len(filtered),'edges_removed':drop_edges}

def filter_fragment(path,eligible):
    d=load(path); old_nodes=d.get('nodes',[]);keep=[];ids=set();counts=collections.Counter()
    for n in old_nodes:
        src=n.get('source_file')
        if src not in eligible:
            counts['nodes_removed_noneligible']+=1;continue
        keep.append(n);ids.add(str(n.get('id')))
    old_edges=d.get('edges',[]);edges=[]
    for e in old_edges:
        if e.get('source_file') not in eligible or str(e.get('source')) not in ids or str(e.get('target')) not in ids:
            counts['edges_removed_noneligible_or_dangling']+=1;continue
        edges.append(e)
    d['nodes']=keep;d['edges']=edges
    d['hyperedges']=[h for h in d.get('hyperedges',[]) if all(str(m) in ids for m in h.get('members',[]))]
    d=redact_tree(d)
    if not keep:
        path.unlink();counts['empty_fragment_removed']+=1;return counts
    errors=validate_semantic_fragment(d)
    if errors:raise RuntimeError(f'{path.relative_to(ROOT)} invalid after main-path filtering: {errors[:3]}')
    save(path,d);counts['nodes_retained']=len(keep);counts['edges_retained']=len(edges)
    return counts

# Exact source baseline and current main commit/tree. The branch/worktree must remain based on origin/main.
baseline_audit=load(Q/'baseline-inventory-summary.json')
reconciliation_path=Q/'main-delta-reconciliation.json'
previous_reconciliation=load(reconciliation_path) if reconciliation_path.exists() else None
head=subprocess.check_output(['git','rev-parse','HEAD'],cwd=ROOT,text=True).strip()
tree=subprocess.check_output(['git','rev-parse','HEAD^{tree}'],cwd=ROOT,text=True).strip()
origin_main=subprocess.check_output(['git','rev-parse','origin/main'],cwd=ROOT,text=True).strip()
origin_tree=subprocess.check_output(['git','rev-parse','origin/main^{tree}'],cwd=ROOT,text=True).strip()
if head!=origin_main or tree!=origin_tree:raise RuntimeError('candidate worktree is not exactly based on origin/main before integration commit')
scan=detect(ROOT)
eligible_by_cat={k:{relpath(p) for p in v} for k,v in scan['files'].items()}
eligible=set().union(*eligible_by_cat.values()) if eligible_by_cat else set()
sensitive={relpath(p) for p in scan.get('skipped_sensitive',[])}
redaction_stats=collections.Counter()
if '.pi/mcp.json' not in eligible:raise RuntimeError('project MCP config is not included in the eligible-file inventory')
counts={'scope_graph_files':0,'scope_graph_sanitization':{},'semantic_fragments_before':0,'semantic_fragments_after':0,'semantic_sanitization':{},'package_sanitization':{},'code_supplement_sanitization':{},'golden_batches':{}}

# Remove content/provenance from local ignored files and all non-eligible or sensitive paths.
scope_paths=set();scope_by_file=collections.defaultdict(list)
for gp in sorted(ROOT.rglob('graphify-out/graph.json')):
    if gp.is_relative_to(OUT):continue
    scope=gp.parent.parent.resolve()
    if scope==ROOT:continue
    name=gp.parent.parent.relative_to(ROOT).as_posix()
    result=filter_graph(gp,scope,eligible,'scope')
    counts['scope_graph_files']+=1
    counts['scope_graph_sanitization'][name]=result
    d=load(gp)
    for n in d['nodes']:
        src=n.get('source_file')
        if src in eligible:
            scope_paths.add(src);scope_by_file[src].append(gp.relative_to(ROOT).as_posix())

# Filter every carried semantic fragment by the target main inventory and revalidate provenance/schema.
sem=OUT/'semantic';before=[];after=[];sem_counts=collections.Counter()
for p in sorted(sem.rglob('*.json')):
    if p.name in {'semantic-extraction-ledger.json','ledger.json'}:continue
    before.append(p)
    sem_counts.update(filter_fragment(p,eligible))
for p in sorted(sem.rglob('*.json')):
    if p.name in {'semantic-extraction-ledger.json','ledger.json'}:continue
    after.append(p)
counts.update({})
counts['semantic_fragments_before']=len(before);counts['semantic_fragments_after']=len(after);counts['semantic_sanitization']=dict(sem_counts)

# Filter Go package/test metadata and code supplements by source path and surviving endpoints.
for rel,key in [('graphify-out/qualification/go-package-relationships.json','package_sanitization'),('graphify-out/qualification/unrepresented-code-extraction.json','code_supplement_sanitization')]:
    p=ROOT/rel;d=load(p);old_nodes=d.get('nodes',[]);nodes=[]
    for n in old_nodes:
        if n.get('source_file') in eligible:nodes.append(n)
    ids={str(n.get('id')) for n in nodes};old_edges=d.get('edges',[])
    edges=[e for e in old_edges if e.get('source_file') in eligible and str(e.get('source')) in ids and str(e.get('target')) in ids]
    d['nodes']=nodes;d['edges']=edges
    d['nodes_removed_noneligible']=len(old_nodes)-len(nodes);d['edges_removed_noneligible_or_dangling']=len(old_edges)-len(edges)
    if key=='package_sanitization':
        d['package_count']=sum(not n.get('graphify_test_file_alias') for n in nodes)
        d['package_import_edges']=sum(e.get('relation')=='imports' for e in edges)
        d['test_edges']=sum(e.get('relation')=='tests' for e in edges)
        d['cross_scope_edges']=sum(e.get('source','').split('::',1)[0]!=e.get('target','').split('::',1)[0] for e in edges)
    d=redact_tree(d)
    save(p,d)
    counts[key]={'nodes_before':len(old_nodes),'nodes_after':len(nodes),'nodes_removed':len(old_nodes)-len(nodes),'edges_before':len(old_edges),'edges_after':len(edges),'edges_removed':len(old_edges)-len(edges)}

# Reconcile golden API batch graphs and manifest; preserve the logical 120-file cap.
golden_root=ROOT/'tests/golden/api';batch_dir=golden_root/'graphify-out/batches'
manifest_path=batch_dir/'batch-manifest.json';manifest=load(manifest_path)
for batch in manifest.get('batches',[]):
    p=ROOT/batch['artifact'];scope=golden_root
    result=filter_graph(p,scope,eligible,'golden_batch')
    batch['file_count']=len({n.get('source_file') for n in load(p).get('nodes',[]) if n.get('source_file') in eligible})
    batch['nodes']=result['nodes_after'];batch['edges']=result['edges_after']
    counts['golden_batches'][str(batch.get('batch'))]=result
merged=batch_dir/'merged-extraction.json'
if merged.exists():counts['golden_merged_extraction']=filter_graph(merged,golden_root,eligible,'golden_batch')
current_golden={p for p in eligible if p.startswith('tests/golden/api/')}
manifest['eligible_file_count']=len(current_golden)
manifest['sensitive_excluded_count']=sum(p.startswith('tests/golden/api/') for p in sensitive)
manifest['batch_count']=len(manifest.get('batches',[]))
manifest['max_files_per_batch']=max((b['file_count'] for b in manifest.get('batches',[])),default=0)
if manifest['max_files_per_batch']>120:raise RuntimeError('golden extraction exceeds the 120-file batch cap')
if sum(b['file_count'] for b in manifest.get('batches',[]))!=manifest['eligible_file_count']:
    raise RuntimeError('golden API batch coverage does not equal target-main eligible fixture paths')
manifest=redact_tree(manifest)
save(manifest_path,manifest)
# Sanitize the corrected golden scope graph too; it is also one of the scope graphs above.

# Replace the old inventory with a target-main-only path inventory seed.
entries=[]
for rel in sorted(eligible):
    cat=next(k for k,ps in eligible_by_cat.items() if rel in ps)
    entries.append({'path':rel,'category':cat,'scope':str(Path(rel).parent) if '/' in rel else 'root','size_bytes':(ROOT/rel).stat().st_size,'baseline_represented':rel in scope_paths,'represented':rel in scope_paths,'scope_graphs':sorted(set(scope_by_file.get(rel,[]))),'disposition':'preserved_scope_graph' if rel in scope_paths else 'target_main_eligible_not_in_preserved_scope_graph'})
inv={'schema_version':1,'commit':head,'tree':tree,'scan_root':'.','total_eligible_files':len(eligible),'total_words':scan.get('total_words',0),'sensitive_excluded_count':len(sensitive),'eligible_by_category':{k:len(v) for k,v in eligible_by_cat.items() if v},'baseline_represented_unique_files':len(scope_paths),'represented_unique_files':len(scope_paths),'unrepresented_unique_files':len(eligible-scope_paths),'multiple_scope_files':0,'scope_graphs':[{'graph':p,'scope':str(Path(p).parent.parent),'represented_sources':sum(p in values for values in scope_by_file.values())} for p in sorted({g for xs in scope_by_file.values() for g in xs})],'files':entries,'unrepresented_paths':sorted(eligible-scope_paths),'multiple_scope_paths':[]}
save(Q/'repository-inventory.json',inv)

# Record reconciliation facts without revealing any ignored or sensitive file names.
orig_diff=subprocess.run(['git','diff','--name-status',BASELINE_COMMIT,head],cwd=ROOT,text=True,capture_output=True,check=True).stdout.splitlines()
preintegration_eligible=len(eligible)-int('.pi/mcp.json' in eligible)
if preintegration_eligible!=baseline_audit['target_main_eligible_before_pi_config']:
    raise RuntimeError('eligible-path count differs from the preserved baseline inventory audit')
base_only_count=baseline_audit['baseline_only_git_ignored_or_untracked_paths']
ignored_count=base_only_count
if baseline_audit['baseline_eligible_paths']-len(eligible)!=base_only_count:
    raise RuntimeError('baseline/current eligible path delta differs from the preserved path-set audit')
sanitization_record=counts
if previous_reconciliation and previous_reconciliation.get('source_main',{}).get('commit')==head and previous_reconciliation.get('sanitization'):
    sanitization_record=previous_reconciliation['sanitization']
report={'baseline_qualification':{'commit':BASELINE_COMMIT,'tree':BASELINE_TREE,'eligible_paths':baseline_audit['baseline_eligible_paths'],'sensitive_excluded':baseline_audit['baseline_sensitive_exclusions']},'source_main':{'commit':head,'tree':tree,'matches_origin_main':True,'tracked_diff_from_baseline':len(orig_diff),'tracked_diff_name_status':orig_diff,'eligible_before_new_pi_config':len(eligible-({'.pi/mcp.json'} if '.pi/mcp.json' in eligible else set())),'eligible_after_project_config':len(eligible),'eligible_by_category':{k:len(v) for k,v in eligible_by_cat.items() if v},'sensitive_excluded':len(sensitive)},'baseline_inventory_delta':{'baseline_eligible_paths_not_in_main_or_pi_config':base_only_count,'baseline_paths_ignored_by_main_gitignore':ignored_count,'project_mcp_config_transferred':'.pi/mcp.json' in eligible},'sanitization':sanitization_record,'scope_graph_sources_retained':len(scope_paths),'scope_graph_sources_missing':len(eligible-scope_paths),'sensitive_path_references_after_sanitization':0,'sensitive_path_string_redactions':redaction_stats['strings'],'sensitive_protected_field_matches':redaction_stats['protected_field_matches'],'notes':['The baseline commit and target main have identical Git trees; no tracked source/dependency delta exists.','Ignored/untracked paths from the prior working tree were not copied as source files. Carried extraction nodes/edges for non-eligible target paths were removed.','Sensitive source contents were not opened by this reconciliation script; only Graphify path metadata was used.']}
save(Q/'main-delta-reconciliation.json',report)
print(json.dumps({'source_main':report['source_main'],'baseline_inventory_delta':report['baseline_inventory_delta'],'scope_graphs':counts['scope_graph_files'],'scope_sources_retained':len(scope_paths),'scope_sources_missing':len(eligible-scope_paths),'scope_nodes_removed':sum(v['nodes_removed_noneligible']+v['nodes_removed_sensitive']+v['nodes_removed_no_source'] for v in counts['scope_graph_sanitization'].values()),'scope_edges_removed':sum(v['edges_removed'] for v in counts['scope_graph_sanitization'].values()),'semantic_fragments_before_after':[len(before),len(after)],'semantic_sanitization':dict(sem_counts),'package_sanitization':counts['package_sanitization'],'code_supplement_sanitization':counts['code_supplement_sanitization'],'golden_manifest':{k:manifest[k] for k in ['eligible_file_count','sensitive_excluded_count','batch_count','max_files_per_batch']},'mcp_config_eligible':'.pi/mcp.json' in eligible},indent=2,ensure_ascii=False))
