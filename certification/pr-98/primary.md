# Independent A11 review of PR 98

Candidate 3250ba9621606cad4dd905315d0523eaaadbf745
Tree 82f3d00bb94b831ba238ffd7687a9fc4cde1d852
Base 181b8e483d6c8ca0fda30e272bb8a0e9f97cf1cf

I reviewed this candidate in the separate Codex session /root/a11. I did not implement or change the proposed files. I read the frozen sources through GitHub and used disposable local copies. The GitHub comparison listed only README.md and the latency and throughput charts under assets/benchmarks. This is an ordinary documentation change covering product discovery, developer onboarding and historical benchmark interpretation.

## Tests

I checked both W11-06 matched-supabase JSONL inputs against the manifest in docs/architecture/W11-06-MATCHED-SUPABASE-BENCHMARK.md. Their SHA-256 values are f398a23edd6c961da76bfc28d34053fcd0d3e7105d3e2b436a400027a7d92627 and 55982ffd58c227afcc811c603dcba9744ff7d02f9e7de5d3eb7102eae9b2b741 respectively. I grouped all 48 records by target, input file, concurrency and scenario using Python. All 16 groups contained three trials and every error count was zero. Arithmetic means of rps and p95ms matched all 24 README numeric results at two decimals. At concurrency 200, dividing 7347.26 by 2822.51 gives 2.60 rounded to two decimals. The lower tuned Supabase read p95 is explicitly disclosed.

I parsed the two charts with ElementTree, checked the 12 displayed results for concurrency 200, compared the embedded geometry with the white horizontal master, and verified the navigation anchors against the README headings. All checks passed. I also inspected compose.yaml and docs/MCP.md for the local service layout and opt-in server statement.

## Findings

No blocking or advisory defects in the reviewed change. The copy distinguishes a historical public-access run from general performance and identifies the measured revision. The AI reference points developers to the API contract and coverage instead of promising unrestricted access.

## Limitations

The tree ID comes from the GitHub tree creation receipt supplied for review. The GitHub gate must independently match the identity. I did not rerun the historical benchmark, deploy software, measure indexing, verify live external pages or review a repository transfer. Recheck owner-specific links if the project moves.

## Verdict

PASS
