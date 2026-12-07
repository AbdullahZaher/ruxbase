# Graph Report - apis  (2026-12-04)

## Corpus Check
- 100 files · ~94,504 words
- Verdict: corpus is large enough that graph structure adds value.

## Summary
- 659 nodes · 1091 edges · 48 communities (42 shown, 6 thin omitted)
- Extraction: 76% EXTRACTED · 24% INFERRED · 0% AMBIGUOUS · INFERRED: 264 edges (avg confidence: 0.8)
- Token cost: 0 input · 0 output

## Graph Freshness
- Built from commit: `4ad12ecd`
- Run `git rev-parse HEAD` and compare to check if the graph is stale.
- Run `graphify update .` after code changes (no API cost).

## Community Hubs (Navigation)
- [[_COMMUNITY_Community 0|Community 0]]
- [[_COMMUNITY_Community 1|Community 1]]
- [[_COMMUNITY_Community 2|Community 2]]
- [[_COMMUNITY_Community 3|Community 3]]
- [[_COMMUNITY_Community 4|Community 4]]
- [[_COMMUNITY_Community 5|Community 5]]
- [[_COMMUNITY_Community 6|Community 6]]
- [[_COMMUNITY_Community 7|Community 7]]
- [[_COMMUNITY_Community 8|Community 8]]
- [[_COMMUNITY_Community 9|Community 9]]
- [[_COMMUNITY_Community 10|Community 10]]
- [[_COMMUNITY_Community 11|Community 11]]
- [[_COMMUNITY_Community 12|Community 12]]
- [[_COMMUNITY_Community 13|Community 13]]
- [[_COMMUNITY_Community 14|Community 14]]
- [[_COMMUNITY_Community 15|Community 15]]
- [[_COMMUNITY_Community 16|Community 16]]
- [[_COMMUNITY_Community 17|Community 17]]
- [[_COMMUNITY_Community 18|Community 18]]
- [[_COMMUNITY_Community 19|Community 19]]
- [[_COMMUNITY_Community 20|Community 20]]
- [[_COMMUNITY_Community 21|Community 21]]
- [[_COMMUNITY_Community 22|Community 22]]
- [[_COMMUNITY_Community 23|Community 23]]
- [[_COMMUNITY_Community 26|Community 26]]
- [[_COMMUNITY_Community 27|Community 27]]
- [[_COMMUNITY_Community 41|Community 41]]
- [[_COMMUNITY_Community 42|Community 42]]
- [[_COMMUNITY_Community 43|Community 43]]
- [[_COMMUNITY_Community 44|Community 44]]
- [[_COMMUNITY_Community 46|Community 46]]
- [[_COMMUNITY_Community 47|Community 47]]

## God Nodes (most connected - your core abstractions)
1. `NewRouter()` - 49 edges
2. `execAfterSuccessTx()` - 29 edges
3. `firstApiError()` - 26 edges
4. `RecordAuthResponse()` - 20 edges
5. `bindRealtimeClusterEvents()` - 17 edges
6. `findAuthCollection()` - 16 edges
7. `RequireSuperuserAuth()` - 16 edges
8. `bindRealtimeEvents()` - 14 edges
9. `realtimeReplayCursorForClient()` - 14 edges
10. `bindClusterForwarding()` - 12 edges

## Surprising Connections (you probably didn't know these)
- `backupDownload()` --calls--> `isIPInList()`  [INFERRED]
  backup.go → middlewares_rate_limit.go
- `bindClusterForwarding()` --calls--> `bindRealtimeBroadcastPresence()`  [INFERRED]
  cluster_forward.go → realtime_broadcast_presence.go
- `bindClusterForwarding()` --calls--> `bindSQLTableGateway()`  [INFERRED]
  cluster_forward.go → sql_table_gateway.go
- `TestSettingsSetClusterModeS3()` --calls--> `NewRouter()`  [INFERRED]
  serve_cluster_test.go → base.go
- `bindClusterForwarding()` --calls--> `bindRealtimeSync()`  [INFERRED]
  cluster_forward.go → realtime_sync.go

## Communities (48 total, 6 thin omitted)

### Community 0 - "Community 0"
Cohesion: 0.10
Nodes (36): authWithOTPForm, iterator, iterator[T], recordAuthWithOTP(), bindRecordCrudApi(), extractUploadedFiles(), hasAuthManageAccess(), randomizedThrottle() (+28 more)

### Community 1 - "Community 1"
Cohesion: 0.17
Nodes (10): bindAIPlatformApi(), bindClusterForwarding(), executeForwardedRequest(), bindCollectionApi(), bindFileApi(), RequireAuth(), RequireSuperuserAuth(), bindOpsApi() (+2 more)

### Community 2 - "Community 2"
Cohesion: 0.09
Nodes (50): SkipSuccessActivityLog(), parsedRealtimeCursor, bindRealtimeApi(), bindRealtimeEvents(), bindRealtimeClusterEvents(), realtimeBroadcastClusterDeleteEvent(), realtimeBroadcastDeletedSnapshot(), realtimeBroadcastReplicationEvent() (+42 more)

### Community 3 - "Community 3"
Cohesion: 0.14
Nodes (18): forwardRequest(), isForwardedRequest(), realtimeClientNodeId(), shouldForwardToClientNode(), forwardedContextKey, forwardedRequest, forwardedResponse, oauth2RedirectData (+10 more)

### Community 4 - "Community 4"
Cohesion: 0.05
Nodes (45): NewRouter(), CustomModelResolve, CustomUser, TestConcurrentThumbsGeneration(), bindHealthApi(), healthCheck(), readinessChecks(), TestMCPRouteWithStaticFiles() (+37 more)

### Community 5 - "Community 5"
Cohesion: 0.17
Nodes (8): EmailChangeConfirmForm, emailChangeRequestForm, newEmailChangeConfirmForm(), recordConfirmEmailChange(), TestRecordConfirmEmailChange(), newEmailChangeRequestForm(), recordRequestEmailChange(), TestRecordRequestEmailChange()

### Community 6 - "Community 6"
Cohesion: 0.11
Nodes (26): MustSubFS(), safeRedirectPath(), Static(), createTestDir(), hasPanicked(), TestMustSubFS(), TestStatic(), TestWrapStdHandler() (+18 more)

### Community 7 - "Community 7"
Cohesion: 0.13
Nodes (14): ToApiError(), batchTransaction(), bindBatchApi(), extractPrefixedFiles(), findNamedMatches(), multipartDataFromInternalRequest(), prepareInternalAction(), processInternalRequest() (+6 more)

### Community 8 - "Community 8"
Cohesion: 0.09
Nodes (20): CORSConfig, DefaultInstallerFunc(), executablePath(), findOrCreateInstallerSuperuser(), findOrCreateInstallerSuperuserNoLock(), loadInstaller(), needInstallerSuperuser(), TestFindOrCreateInstallerSuperuserConcurrently() (+12 more)

### Community 9 - "Community 9"
Cohesion: 0.11
Nodes (15): NewApiError(), NewBadRequestError(), NewForbiddenError(), NewInternalServerError(), codeData(), NormalizeDatabaseError(), PrincipalFromEvent(), SanitizeErrorString() (+7 more)

### Community 10 - "Community 10"
Cohesion: 0.14
Nodes (18): bindMCPApi(), mcpRequestKey, oauth2MockProvider, TestRecordAuthWithOAuth2(), Dispatcher, schemaCollection, schemaField, allowed() (+10 more)

### Community 11 - "Community 11"
Cohesion: 0.08
Nodes (24): authMethodsResponse, impersonateForm, mfaResponse, oauth2Response, otpResponse, passwordResponse, providerInfo, findAuthCollection() (+16 more)

### Community 12 - "Community 12"
Cohesion: 0.14
Nodes (9): backupDownload(), bindBackupApi(), backupFileInfo, maxBytesReader, applyBodyLimit(), BodyLimit(), dynamicCollectionBodyLimit(), newMaxBytesReader() (+1 more)

### Community 13 - "Community 13"
Cohesion: 0.18
Nodes (4): aiDiscoverTools(), aiInvokeTool(), aiRequestApproval(), checkAgentCallerAccess()

### Community 14 - "Community 14"
Cohesion: 0.22
Nodes (6): bindUIExtensions(), copyExtensionMainjs(), GzipConfig, gzipResponseWriter, Gzip(), GzipWithConfig()

### Community 15 - "Community 15"
Cohesion: 0.06
Nodes (18): collectionCreate(), collectionDelete(), collectionDryRunView(), collectionsList(), collectionUpdate(), collectionView(), collectionsImport(), collectionsImportForm (+10 more)

### Community 16 - "Community 16"
Cohesion: 0.29
Nodes (8): CheckPreparedLoopback(), normalizePreparedServeError(), preparedLoopbackHandler(), prepareLoopbackApp(), ServePreparedLoopback(), TestPreparedLoopbackRequiresManifest(), TestPreparedLoopbackRoutes(), PreparedLoopbackConfig

### Community 18 - "Community 18"
Cohesion: 0.42
Nodes (9): createTestBackups(), ensureNoBackups(), getBackupFiles(), TestBackupsCreate(), TestBackupsDelete(), TestBackupsDownload(), TestBackupsList(), TestBackupsRestore() (+1 more)

### Community 19 - "Community 19"
Cohesion: 0.29
Nodes (8): runSQLForm, runSQLResult, runSQLResultColumn, bindSQLApi(), executeQuery(), readQueryRows(), runSQL(), splitSQLStatements()

### Community 20 - "Community 20"
Cohesion: 0.31
Nodes (4): controlPlaneProjectCreate(), controlPlaneProjectStatusUpdate(), studioActorInfo(), studioJobReplay()

### Community 21 - "Community 21"
Cohesion: 0.13
Nodes (3): TestRecordCrudDelete(), TestRecordCrudList(), TestRecordCrudUpdate()

### Community 22 - "Community 22"
Cohesion: 0.40
Nodes (4): TestMemoizeRealtimeGuestAccessCheck(), memoizeRealtimeGuestAccessCheck(), realtimeGuestAccessCheckKey(), realtimeAccessCheck

### Community 27 - "Community 27"
Cohesion: 0.83
Nodes (3): createTestExtensions(), TestUIExtensions_Files(), TestUIExtensions_Mainjs()

### Community 41 - "Community 41"
Cohesion: 0.17
Nodes (7): RequireSameCollectionContextAuth(), RequireSuperuserOrOwnerAuth(), TestRequireAuth(), TestRequireSameCollectionContextAuth(), TestRequireSuperuserAuth(), TestRequireSuperuserOrOwnerAuth(), bindRecordAuthApi()

### Community 42 - "Community 42"
Cohesion: 0.27
Nodes (9): broadcastRequestForm, realtimeClientIdPrefix(), presenceRequestForm, bindRealtimeBroadcastPresence(), realtimeBroadcast(), realtimeCleanupClientPresence(), realtimeDispatchToTopic(), realtimePresence() (+1 more)

### Community 43 - "Community 43"
Cohesion: 0.29
Nodes (4): batchSyncRequest, mutationResult, bindRealtimeSync(), syncMutation

## Knowledge Gaps
- **37 isolated node(s):** `tableDetailResponse`, `recordData`, `realtimeReplayStoredEvent`, `oauth2RedirectData`, `backupFileInfo` (+32 more)
  These have ≤1 connection - possible missing edges or undocumented components.
- **6 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **Why does `NewRouter()` connect `Community 4` to `Community 0`, `Community 1`, `Community 2`, `Community 6`, `Community 7`, `Community 8`, `Community 41`, `Community 10`, `Community 12`, `Community 44`, `Community 14`, `Community 15`, `Community 47`, `Community 16`, `Community 19`?**
  _High betweenness centrality (0.378) - this node is a cross-community bridge._
- **Why does `bindClusterForwarding()` connect `Community 1` to `Community 3`, `Community 4`, `Community 9`, `Community 42`, `Community 43`, `Community 46`?**
  _High betweenness centrality (0.129) - this node is a cross-community bridge._
- **Why does `execAfterSuccessTx()` connect `Community 15` to `Community 0`, `Community 2`, `Community 3`, `Community 5`, `Community 11`?**
  _High betweenness centrality (0.093) - this node is a cross-community bridge._
- **Are the 48 inferred relationships involving `NewRouter()` (e.g. with `TestRealtimeAuthRecordDeleteEvent()` and `TestRealtimeAuthRecordUpdateEvent()`) actually correct?**
  _`NewRouter()` has 48 INFERRED edges - model-reasoned connections that need verification._
- **Are the 27 inferred relationships involving `execAfterSuccessTx()` (e.g. with `realtimeSetSubscriptions()` and `recordConfirmEmailChange()`) actually correct?**
  _`execAfterSuccessTx()` has 27 INFERRED edges - model-reasoned connections that need verification._
- **Are the 23 inferred relationships involving `firstApiError()` (e.g. with `recordConfirmEmailChange()` and `recordConfirmVerification()`) actually correct?**
  _`firstApiError()` has 23 INFERRED edges - model-reasoned connections that need verification._
- **Are the 13 inferred relationships involving `RecordAuthResponse()` (e.g. with `recordAuthRefresh()` and `TestRecordAuthResponseAuthRuleCheck()`) actually correct?**
  _`RecordAuthResponse()` has 13 INFERRED edges - model-reasoned connections that need verification._