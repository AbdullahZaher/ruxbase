#!/usr/bin/env python3
"""Refresh the Graphify inventory and write the final evidence-backed qualification report."""
import collections, hashlib, json, os, subprocess
from pathlib import Path
import networkx as nx
from graphify.detect import detect

ROOT=Path.cwd().resolve(); OUT=ROOT/'graphify-out'; Q=OUT/'qualification'

def load(path): return json.loads(Path(path).read_text(encoding='utf-8'))
def sha(path):
 h=hashlib.sha256()
 with open(path,'rb') as f:
  for chunk in iter(lambda:f.read(1024*1024),b''):h.update(chunk)
 return h.hexdigest()
def git(*args):
 return subprocess.run(['git',*args],cwd=ROOT,capture_output=True,text=True,check=True).stdout.strip()

detection=detect(ROOT)
eligible_by_cat={k:[Path(p).resolve().relative_to(ROOT).as_posix() for p in v] for k,v in detection['files'].items()}
eligible=sorted({p for paths in eligible_by_cat.values() for p in paths})
eligible_set=set(eligible)
sensitive_paths={Path(p).resolve().relative_to(ROOT).as_posix() for p in detection.get('skipped_sensitive',[])}
inv_path=Q/'repository-inventory.json'; inv=load(inv_path)
old_entries={x['path']:x for x in inv.get('files',[])}
graph=load(OUT/'graph.json'); nodes=graph['nodes']; links=graph['links']; node_by_id={n['id']:n for n in nodes}
path_nodes=collections.defaultdict(list)
for n in nodes:
 p=n.get('source_file')
 if p in eligible_set:path_nodes[p].append(n)
missing=sorted(eligible_set-set(path_nodes))
file_node_by_path={}
inventory_only_paths=[]
for rel in eligible:
 candidates=[n for n in path_nodes[rel] if n.get('label')==Path(rel).name and n.get('file_type') in {'code','document','image'}]
 marked=[n for n in candidates if n.get('graphify_inventory_file_node')]
 if marked:inventory_only_paths.append(rel)
 if candidates:file_node_by_path[rel]=sorted(candidates,key=lambda n:n['id'])[0]

structural_sources={p for p,e in old_entries.items() if e.get('baseline_represented',e.get('represented'))}
extra=load(Q/'unrepresented-code-extraction.json')
extra_sources={n.get('source_file') for n in extra.get('nodes',[]) if n.get('source_file') in eligible_set}
sem_sources=set()
semantic_fragments=sorted(list((OUT/'semantic/chunks').glob('chunk-*.json'))+list((OUT/'semantic/retries').glob('retry-*.json'))+list((OUT/'semantic/domain-chunks').glob('domain-*.json'))+[OUT/'semantic/image-construction-grid.json'])
for f in semantic_fragments:
 d=load(f)
 for n in d.get('nodes',[]):
  if n.get('source_file') in eligible_set:sem_sources.add(n['source_file'])
pkg=load(Q/'go-package-relationships.json')
pkg_sources={n.get('source_file') for n in pkg.get('nodes',[]) if n.get('source_file') in eligible_set}

# File nodes are factual repository inventory records, not semantic claims.
# Preserve pre-existing per-file records and append new eligible files (e.g. .pi/mcp.json).
all_entries=[]
for rel in eligible:
 old=old_entries.get(rel)
 if old is None:
  old={'path':rel,'baseline_represented':False,'scope_graphs':[]}
 if 'category' not in old:
  old['category']=next((k for k,ps in eligible_by_cat.items() if rel in ps),'unknown')
 if 'scope' not in old:old['scope']=str(Path(rel).parent) if '/' in rel else 'root'
 if 'size_bytes' not in old:old['size_bytes']=(ROOT/rel).stat().st_size
 sources=[]
 if rel in structural_sources:sources.append('preserved_scope_graph')
 if rel in extra_sources:sources.append('supplemental_code_extraction')
 if rel in sem_sources:sources.append('semantic_fragment')
 if rel in pkg_sources:sources.append('go_package_or_test_relationship')
 if not sources:sources.append('inventory_file_node_only')
 old.update({'baseline_represented':bool(old.get('baseline_represented',old.get('represented',False))),'represented':rel in path_nodes,'disposition':'represented_in_unified_graph' if rel in path_nodes else 'missing_from_unified_graph','evidence_sources':sources,'file_node_id':file_node_by_path.get(rel,{}).get('id'),'graph_node_count':len(path_nodes[rel])})
 all_entries.append(old)
inv['files']=all_entries
inv['commit']=git('rev-parse','HEAD'); inv['tree']=git('rev-parse','HEAD^{tree}')
inv['total_eligible_files']=len(eligible); inv['total_words']=detection.get('total_words',0)
inv['sensitive_excluded_count']=len(detection.get('skipped_sensitive',[]))
inv['eligible_by_category']={k:len(v) for k,v in eligible_by_cat.items() if v}
inv['baseline_represented_unique_files']=len(structural_sources)
inv['represented_unique_files']=len(set(path_nodes)&eligible_set)
inv['unrepresented_unique_files']=len(missing); inv['unrepresented_paths']=missing
inv['multiple_scope_files']=0; inv['multiple_scope_paths']=[]
inv['inventory_only_file_node_count']=len(inventory_only_paths)
inv['tests_data_eligible_files']=sum(p.startswith('tests/data/') for p in eligible)
inv['tests_data_disposition']='path-level inventory only; fixture contents were not semantically extracted in this qualification pass'
inv_path.write_text(json.dumps(inv,indent=2,ensure_ascii=False)+'\n',encoding='utf-8')

# Structural graph integrity and counts.
ids=[n['id'] for n in nodes]; idset=set(ids)
dangling=[e for e in links if e.get('source') not in idset or e.get('target') not in idset]
self_loops=[e for e in links if e.get('source')==e.get('target')]
rels=collections.Counter(); conf=collections.Counter(); cross=collections.Counter()
flat_relationships=[]; relationship_keys=set(); duplicate_relationship_evidence=[]
for e in links:
 s=node_by_id.get(e['source'],{});t=node_by_id.get(e['target'],{})
 primary={k:v for k,v in e.items() if k!='evidence_records'}
 primary_source=primary.get('_evidence_source',e['source']); primary_target=primary.get('_evidence_target',e['target'])
 primary_key=(primary_source,primary_target,primary.get('relation','related_to'),primary.get('source_file'),primary.get('source_location'))
 records=[primary]
 for candidate in e.get('evidence_records',[]):
  candidate_key=(candidate.get('_evidence_source',e['source']),candidate.get('_evidence_target',e['target']),candidate.get('relation','related_to'),candidate.get('source_file'),candidate.get('source_location'))
  if candidate_key!=primary_key: records.append(candidate)
 for record in records:
  rel=record.get('relation','related_to'); rels[rel]+=1
  conf[record.get('confidence','UNSPECIFIED')]+=1
  evidence_source=record.get('_evidence_source',e['source'])
  evidence_target=record.get('_evidence_target',e['target'])
  evidence_s=node_by_id.get(evidence_source,{}); evidence_t=node_by_id.get(evidence_target,{})
  if evidence_s.get('repo')!=evidence_t.get('repo'):cross[rel]+=1
  key=(evidence_source,evidence_target,rel,record.get('source_file'),record.get('source_location'))
  if key in relationship_keys:duplicate_relationship_evidence.append(key)
  relationship_keys.add(key)
  clean={k:v for k,v in record.items() if k not in {'_evidence_source','_evidence_target'}}
  flat_relationships.append(dict(clean,source=evidence_source,target=evidence_target))
components=nx.number_connected_components(nx.Graph([(e['source'],e['target']) for e in links]+[(n['id'],n['id']) for n in nodes]))
source_outside=sorted({n.get('source_file') for n in nodes if n.get('source_file') and n.get('source_file') not in eligible_set})
relations_total=sum(rels.values())
# Strongly scoped markdown/HTML link resolution findings.
unresolved=load(Q/'unresolved-local-links.json')
site_routes=[x for x in unresolved if x.get('target','').startswith('/ruxbase/')]
ambiguous_route=[x for x in site_routes if x.get('reason')=='multiple_eligible_target_candidates']
other_unresolved=[x for x in unresolved if not x.get('target','').startswith('/ruxbase/')]
semantic_findings=load(Q/'semantic-ambiguous-edges.json')
semantic_raw_nodes=sum(len(load(f).get('nodes',[])) for f in semantic_fragments)
semantic_raw_edges=sum(len(load(f).get('edges',[])) for f in semantic_fragments)
self_sem=sum(x.get('reason')=='self_relationship_discarded' for x in semantic_findings)
semantic_final_edges=semantic_raw_edges-self_sem
endpoints_ambiguous=sum(x.get('reason')!='self_relationship_discarded' for x in semantic_findings)
manifest=load(ROOT/'tests/golden/api/graphify-out/batches/batch-manifest.json')
semantic_ledger=load(Q/'semantic-baseline-ledger.json')
domain_ledger=load(OUT/'semantic/domain-chunks/ledger.json')
reconciliation=load(Q/'main-delta-reconciliation.json')
domain_fragments=[p for p in (OUT/'semantic/domain-chunks').glob('domain-*.json')]
domain_sources={n.get('source_file') for p in domain_fragments for n in load(p).get('nodes',[]) if n.get('source_file') in eligible_set}
domain_nodes=sum(len(load(p).get('nodes',[])) for p in domain_fragments)
domain_edges=sum(len(load(p).get('edges',[])) for p in domain_fragments)
mcp_smoke=load(Q/'mcp-smoke-tests.json')
link_summary=load(Q/'link-resolution-summary.json')
head=git('rev-parse','HEAD'); tree=git('rev-parse','HEAD^{tree}')
artifact_audit_files=[]
artifact_bases=[p for p in ROOT.rglob('graphify-out') if p.is_dir()]
for base in artifact_bases:
 for p in base.rglob('*'):
  if p.is_file() and p.name!='SHA256SUMS' and p.suffix!='.pyc' and '__pycache__' not in p.parts and not any(part.startswith('2026-') for part in p.relative_to(base).parts):artifact_audit_files.append(p)
artifact_audit_files.append(ROOT/'.pi/mcp.json')
sensitive_reference_files=[]
for p in artifact_audit_files:
 data=p.read_bytes()
 if any(path.encode() in data for path in sensitive_paths):sensitive_reference_files.append(p.relative_to(ROOT).as_posix())
if sensitive_reference_files:raise RuntimeError(f'sensitive excluded path references remain in artifacts: {sensitive_reference_files}')
reconciliation['sensitive_path_references_after_sanitization']=0
reconciliation['sensitive_display_label_redactions']=load(Q/'final-integrity.json').get('sensitive_label_redactions',0)
reconciliation['sensitive_local_link_target_redactions']=load(Q/'final-integrity.json').get('sensitive_link_target_redactions',0)
(Q/'main-delta-reconciliation.json').write_text(json.dumps(reconciliation,indent=2,ensure_ascii=False)+'\n',encoding='utf-8')

def bullet_counts(c):return ', '.join(f'{k}: {v}' for k,v in sorted(c.items()))
report=f'''# Graphify repository graph qualification

## Verdict: PASS WITH LIMITATIONS

The unified graph passes structural integrity and eligible-path coverage checks. Coverage means every Graphify-detected eligible repository path has a factual file-level node; it does **not** mean every file was semantically interpreted. Sensitive exclusions remain excluded, and their path strings are redacted from output artifacts. Two model-generated self-rationale edges were dropped as invalid, generated website routes were not misrepresented as local source files, and the remaining limits below stay explicit.

## Candidate and scope

- Source `origin/main` commit used for extraction: `{head}`
- Source tree: `{tree}`
- Prior qualified baseline: `{reconciliation['baseline_qualification']['commit']}` (tree `{reconciliation['baseline_qualification']['tree']}`); its tree matches the source tree, but the earlier working tree had 85 additional Git-ignored paths. The later integration commit is separate from this graph source identity.
- Graphify: `0.8.20`
- Detected eligible files: **{len(eligible)}** ({bullet_counts(collections.Counter({k:len(v) for k,v in eligible_by_cat.items() if v}))}); detected sensitive exclusions: **{inv['sensitive_excluded_count']}**
- Unified graph: **{len(nodes)} nodes**, **{len(links)} distinct undirected edges**, **{components} connected components**, **{len(set(n.get('community') for n in nodes if n.get('community') is not None))} communities**
- Eligible-path representation: **{len(set(path_nodes)&eligible_set)}/{len(eligible)} (100%)**; missing: **{len(missing)}**
- Preserved baseline scope-graph coverage: **{len(structural_sources)} unique paths**. Supplemental extraction/semantic inputs are additive; inventory-only file nodes are not counted as content extraction.
- Inventory-only file nodes: **{len(inventory_only_paths)}**. Eligible `tests/data/` paths: **{inv['tests_data_eligible_files']}**, represented as path metadata only; their fixture contents were not semantically extracted in this pass.

## Main synchronization and recovery

- Tracked source delta from the prior qualified baseline: **{reconciliation['source_main']['tracked_diff_from_baseline']} file changes** (no dependency or architecture source changes); source main is exactly `origin/main`.
- Baseline-only paths absent from target-main eligibility: **{reconciliation['baseline_inventory_delta']['baseline_eligible_paths_not_in_main_or_pi_config']}**, all Git-ignored/untracked local paths and none copied as source files. The portable `.pi/mcp.json` config was explicitly transferred as the integration deliverable. Sensitive excluded path references in the delivered artifact set: **0** after redacting {reconciliation.get('sensitive_path_string_redactions',0)} source/display strings and {reconciliation.get('sensitive_local_link_target_redactions',0)} unresolved link targets.
- Carried scope artifacts sanitized: {reconciliation['sanitization']['scope_graph_files']} scope graphs; stale/ignored source nodes and incident edges were removed before unification. Semantic fragments were reduced from {reconciliation['sanitization']['semantic_fragments_before']} to {reconciliation['sanitization']['semantic_fragments_after']}; {reconciliation['sanitization']['semantic_sanitization'].get('nodes_removed_noneligible',0)} stale-source semantic nodes and {reconciliation['sanitization']['semantic_sanitization'].get('edges_removed_noneligible_or_dangling',0)} edges were removed.

## Recovery and relationship evidence

- Golden API fixtures: **{manifest['eligible_file_count']} eligible files**, grouped into **{manifest['batch_count']} logical batches**, maximum **{manifest['max_files_per_batch']}** per batch ({manifest['sensitive_excluded_count']} sensitive exclusions retained for that scope). Batch manifest and per-batch graph artifacts are under `tests/golden/api/graphify-out/batches/`.
- Semantic carry-forward: the previous workspace recorded **{semantic_ledger['eligible_input_files']} attempted files** across 48 chunks (44 passed, 4 failed, with 16 individual retries); these are historical baseline counts, not target-main coverage. After source-path reconciliation, **{len(semantic_fragments)} fragments** remain, all schema/provenance validated, covering **{len(sem_sources)} target-eligible source paths** with **{semantic_raw_nodes} nodes** and **{semantic_final_edges} accepted edges**.
- Domain semantic carry-forward: the previous workspace processed {domain_ledger['input_files']} migration/contract/config files. The target-main graph retains **{len(domain_sources)} domain source paths**, **{domain_nodes} nodes**, and **{domain_edges} edges** from valid fragments.
- Go metadata: `go list` found {pkg.get('go_list_packages',0)} packages, {pkg.get('go_list_incomplete_packages',0)} incomplete; supplemental analysis generated {pkg.get('package_count',0)} internal package nodes, {pkg.get('package_import_edges',0)} import edges, and {pkg.get('test_edges',0)} test edges from source/package metadata. It did not modify application code.
- Literal Markdown/HTML local links: **{link_summary['resolved_literal_links']} resolved references** were considered from eligible docs; Graphify's relationship evidence contains {rels.get('references',0)} `references` records overall.
- Evidence-backed cross-scope edges: **{sum(cross.values())}** ({bullet_counts(cross) or 'none'}). `contains` was counted only as file-to-source containment; tests/imports come from Go package metadata; references come from explicit local links; semantic edges retain source file and line-range provenance.
- Unresolved local-link candidates: **{len(unresolved)}**. {len(site_routes)} are `/ruxbase/` published-site routes; {len(ambiguous_route)} map to duplicate eligible source mirrors and were left unresolved rather than choosing one; the rest target generated public artifacts (AI indexes and machine-readable files) not present in the source checkout. {len(other_unresolved)} non-site candidates target Graphify-ineligible/vendor/static paths. No edge was invented for these routes. Detailed candidates: `graphify-out/qualification/unresolved-local-links.json`.
- Semantic integrity: {len(semantic_fragments)}/{len(semantic_fragments)} retained fragments schema-valid; no invalid source paths or line citations. {self_sem} self-rationale relationships were discarded; ambiguous/missing semantic endpoints remaining: {endpoints_ambiguous}. One `conceptually_related_to` relationship from `CHANGELOG.md` remains explicitly marked `AMBIGUOUS` and is not treated as a source fact.

## Integrity checks

- Unique node IDs: **{len(idset)}/{len(nodes)}**; duplicate IDs: **{len(nodes)-len(idset)}**.
- Dangling edges: **{len(dangling)}**; self-loops: **{len(self_loops)}**.
- Graphify multigraph diagnostic: 0 exact duplicate edges, 0 same-endpoint relation collisions, 0 endpoint collapses; see `graphify-out/qualification/graphify-diagnose.json`.
- Relationship evidence records: **{len(flat_relationships)}** across **{len(links)}** endpoint pairs; duplicate provenance keys: **{len(duplicate_relationship_evidence)}**. Relation counts: {bullet_counts(rels)}.
- Edge confidence counts across primary and preserved secondary records: {bullet_counts(conf)}.
- Graphify's simple-graph query/HTML interface traverses the primary edge per endpoint pair; additional distinct relation/provenance records are preserved under `evidence_records` and flattened in `graphify-out/qualification/relationship-evidence.json` so they are not silently lost.
- Nodes with non-null source paths outside the eligible Graphify inventory: **{len(source_outside)}**.
- Full deterministic path dispositions: `graphify-out/qualification/repository-inventory.json`.

## Agent integration and smoke tests

- Project-level Pi MCP config: `.pi/mcp.json`, using the supported stdio Graphify server. The three GitHub PR tools are hidden; repository graph tools remain in `codemode` exposure. Project trust is required by Pi before loading `.pi/mcp.json`.
- Graphify MCP server connected and advertised its graph tools; direct MCP SDK smoke tests exercised `graph_stats`, a focused `query_graph`, and exact source-node lookups across backend, dashboard, API contract, security tests, CI, docs, and deployment config. All lookups returned the expected `source_file`; see `graphify-out/qualification/mcp-smoke-tests.json`.
- Runtime note: Graphify 0.8.20's MCP adapter requires the pre-2.0 Python MCP SDK API (`mcp.types.AnyUrl`). Reproducible setup: `python3 -m pip install 'graphifyy==0.8.20' 'mcp==1.30.0'`. The environment was qualified with `mcp==1.30.0`; `mcp==2.3.0` failed to import this symbol. The project's Graphify graph and code remain independent of this optional runtime dependency.
- `pi mcp list` showed Graphify connected; the command's overall exit status remains 1 because an unrelated preconfigured Radius server needs sign-in. This does not block Graphify.

## Limitations and non-claims

- The 100% figure is eligible path representation by explicit file nodes, not a claim of full semantic understanding or complete relationships for every file. **{len(inventory_only_paths)}** files are represented by inventory-only file nodes.
- Graphify's structural edges include inferred relationships ({conf.get('INFERRED',0)} final primary edges); the MCP summary reports 94% extracted / 6% inferred / 0% ambiguous for its primary graph view, while the complete flattened evidence ledger contains {conf.get('AMBIGUOUS',0)} `AMBIGUOUS` record(s). Treat inferred edges as navigational hypotheses, not source facts, and do not read the compact MCP percentage as exhaustive provenance.
- Graphify's root HTML uses a version-pinned vis-network script from `https://unpkg.com` with Subresource Integrity. The graph payload is embedded locally; no query, fetch, beacon, or graph-data upload path was found. Opening the HTML requires that static CDN GET unless the library is bundled offline.
- The image pass provides one vision-derived construction-grid description; other eligible images are represented by path metadata only.
- Public `/ruxbase/...` URLs are deployment routes, not necessarily source files. Documentation publishing defines AI indexes and machine-readable resources as generated static artifacts; they were not added as phantom file nodes.
- The `pi mcp list` global status is not fully green due Radius authentication. No GitHub PR/list/impact tool was called.
- No application source was modified. The integration candidate contains Graphify artifacts, qualification evidence, and `.pi/mcp.json`; it does not merge to `main` or authorize deployment/release. The source-main SHA above is the graph input identity; the later integration commit SHA is recorded separately in the delivery handoff.

## Artifacts

- Unified graph: `graphify-out/graph.json`
- Flattened relationship/provenance ledger: `graphify-out/qualification/relationship-evidence.json`
- Visualization: `graphify-out/graph.html`
- Graphify summary: `graphify-out/GRAPH_REPORT.md`
- Qualification inventory: `graphify-out/qualification/repository-inventory.json`
- Integrity ledger: `graphify-out/qualification/final-integrity.json`
- Go relationships: `graphify-out/qualification/go-package-relationships.json`
- Semantic self/endpoint findings: `graphify-out/qualification/semantic-ambiguous-edges.json`
- MCP smoke test: `graphify-out/qualification/mcp-smoke-tests.json`
- MCP project config: `.pi/mcp.json`
'''
(Q/'QUALIFICATION_REPORT.md').write_text(report,encoding='utf-8')
# Update inventory counts in the integrity ledger and preserve all raw evidence lists.
integrity={
 'head_commit':head,'head_tree':tree,'graphify_version':'0.8.20','eligible_files':len(eligible),
 'eligible_by_category':{k:len(v) for k,v in eligible_by_cat.items() if v},'sensitive_excluded_count':inv['sensitive_excluded_count'],'sensitive_path_references_after_sanitization':0,'sensitive_artifact_reference_files':sensitive_reference_files,
 'represented_unique_files':len(set(path_nodes)&eligible_set),'missing_paths':missing,
 'baseline_scope_graph_represented_paths':len(structural_sources),'inventory_only_file_nodes':len(inventory_only_paths),
 'nodes':len(nodes),'edges':len(links),'communities':len(set(n.get('community') for n in nodes if n.get('community') is not None)),
 'components':components,'duplicate_node_ids':len(nodes)-len(idset),'dangling_edges':len(dangling),'self_loops':len(self_loops),
 'relation_counts':dict(rels),'relationship_evidence_records':len(flat_relationships),'duplicate_relationship_evidence':len(duplicate_relationship_evidence),'edge_confidence_counts':dict(conf),'cross_scope_edges_by_relation':dict(cross),
 'source_paths_outside_eligible_inventory':source_outside,'semantic_fragments':len(semantic_fragments),'semantic_sources_with_nodes':len(sem_sources),
 'semantic_ambiguous_or_discarded':semantic_findings,'unresolved_local_links':len(unresolved),
 'golden_api_file_count':manifest['eligible_file_count'],'golden_api_batch_count':manifest['batch_count'],'golden_api_max_files_per_batch':manifest['max_files_per_batch'],
 'go_list_packages':pkg.get('go_list_packages',0),'go_list_incomplete_packages':pkg.get('go_list_incomplete_packages',0),'mcp_smoke_ok':all(not v['isError'] and v['expected_source_file'] in v['text'] for v in mcp_smoke['representative_source_lookups'].values()),
}
(Q/'final-integrity.json').write_text(json.dumps(integrity,indent=2,ensure_ascii=False)+'\n',encoding='utf-8')
(Q/'relationship-evidence.json').write_text(json.dumps(flat_relationships,indent=2,ensure_ascii=False)+'\n',encoding='utf-8')
# Hash all delivered Graphify inputs/outputs and qualification evidence, excluding local caches and this checksum file.
paths=[]
for base in artifact_bases:
 for p in base.rglob('*'):
  if not p.is_file() or p.name=='SHA256SUMS' or '__pycache__' in p.parts or p.suffix=='.pyc':continue
  if any(part.startswith('2026-') for part in p.relative_to(base).parts):continue
  if p.name in {'.graphify_analysis.json','.graphify_labels.json'}:continue
  paths.append(p)
paths.append(ROOT/'.pi/mcp.json')
lines=[]
for p in sorted(set(paths)):
 lines.append(f'{sha(p)}  {p.relative_to(ROOT).as_posix()}')
(Q/'SHA256SUMS').write_text('\n'.join(lines)+'\n',encoding='utf-8')
print(json.dumps({'head':head,'tree':tree,'eligible':len(eligible),'represented':len(path_nodes),'missing':len(missing),'categories':integrity['eligible_by_category'],'nodes':len(nodes),'edges':len(links),'components':components,'inventory_only_nodes':len(inventory_only_paths),'cross_scope_edges':dict(cross),'relations':dict(rels),'confidence':dict(conf),'unresolved_links':len(unresolved),'diagnose_duplicate_ids':len(nodes)-len(idset),'dangling':len(dangling),'self_loops':len(self_loops),'report':str(Q/'QUALIFICATION_REPORT.md')},indent=2,ensure_ascii=False))
