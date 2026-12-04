#!/usr/bin/env python3
"""Exercise the configured Graphify MCP server without calling its GitHub tools."""
import asyncio, json
from pathlib import Path
from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client

SOURCE_NODES = {
    'backend_api': ('apis/record_crud_rls.go', 'apis::record_crud_rls_go'),
    'dashboard_frontend': ('ui/src/pb.js', 'ui::src_pb_js'),
    'database_contract': ('docs/contracts/openapi.json', 'docs::contracts_openapi_json'),
    'security_test': ('tests/e2e/rls_test.go', 'tests_e2e::rls_test_go'),
    'infrastructure_ci': ('.github/workflows/ci.yml', 'github::file_b803fcb7f17ed923'),
    'documentation': ('docs/COMPATIBILITY.md', 'docs::compatibility_md'),
    'deployment_config': ('docker-compose.dev.yml', 'root::file_9542f82d64bbeebd'),
}

async def main():
    params = StdioServerParameters(command='python3', args=['-m','graphify.serve','graphify-out/graph.json'], cwd='.')
    async with stdio_client(params) as (read, write):
        async with ClientSession(read, write) as session:
            initialized = await session.initialize()
            tools = await session.list_tools()
            tool_names = [t.name for t in tools.tools]
            lookups = {}
            for area, (source, node_id) in SOURCE_NODES.items():
                result = await session.call_tool('get_node', {'label': node_id})
                lookups[area] = {
                    'expected_source_file': source,
                    'isError': result.isError,
                    'text': '\n'.join(c.text for c in result.content if getattr(c,'text',None)),
                }
            query = await session.call_tool('query_graph', {
                'question': 'TestRLSStrictMode', 'depth': 2, 'token_budget': 500
            })
            stats = await session.call_tool('graph_stats', {})
            stats_text = '\n'.join(c.text for c in stats.content if getattr(c,'text',None))
            payload = {
                'mcp_protocol_version': getattr(initialized, 'protocolVersion', None),
                'server_name': initialized.serverInfo.name if initialized.serverInfo else None,
                'server_version': initialized.serverInfo.version if initialized.serverInfo else None,
                'tools': tool_names,
                'representative_source_lookups': lookups,
                'focused_query': {
                    'question': 'TestRLSStrictMode',
                    'isError': query.isError,
                    'text': '\n'.join(c.text for c in query.content if getattr(c,'text',None)),
                },
                'graph_stats': stats_text,
                'github_tools_called': False,
            }
            out=Path('graphify-out/qualification/mcp-smoke-tests.json')
            out.write_text(json.dumps(payload, indent=2, ensure_ascii=False), encoding='utf-8')
            print(json.dumps({'server_name':payload['server_name'],'server_version':payload['server_version'],'tools':tool_names,'graph_stats':stats_text,'source_lookups':{k:{'isError':v['isError'],'source_verified':v['expected_source_file'] in v['text'],'summary':v['text'][:180]} for k,v in lookups.items()},'focused_query':payload['focused_query']['text'][:500],'output':str(out)},indent=2,ensure_ascii=False))

if __name__ == '__main__': asyncio.run(main())
