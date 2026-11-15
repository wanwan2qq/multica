# 上游同步记录

每次 rebase upstream/main 后记录，用于复盘冲突和跟踪上游变化。

格式：日期、上游版本范围、commit 数量、冲突文件、处理方式。

---

## 2026-08-18 — v0.4.25 → v0.4.28

- **范围**：`v0.4.25..v0.4.28`（74 commits）
- **上游版本**：v0.4.25 → v0.4.26 → v0.4.27 → v0.4.28
- **冲突文件**（2 个）：

| 文件 | 冲突原因 | 处理 |
|------|---------|------|
| `packages/core/api/schemas.ts` | 上游新增 `WorkspaceMcpServer`/`ShareLink`/`JoinShareLink` 等 schema，与我们的 `KnowledgeTree`/`KnowledgeFile` schema 都在文件末尾 | 保留两边，KB schema 加 `KB-HOOK` 注释 |
| `packages/core/api/schemas.test.ts` | 上游新增 issue status catalog 测试，与我们的 knowledge schema 测试 | 保留两边测试块 |

- **KB-HOOK 补丁验证**：`app-sidebar.tsx` 中 `pluginWorkspaceNavItems` 正确应用到新版 `workspaceNav` 数组；`router.go` 中 knowledge 路由正确挂载
- **推送问题**：HTTPS OAuth 无权写 `.github/workflows/ci.yml`，改用 SSH push

## 2026-08-18 — 待同步（3 commits）

当前 upstream/main 领先 3 个 commit：

| Commit | 日期 | 说明 |
|--------|------|------|
| `0b9dcc679` | 2026-08-18 | fix(agent): preserve Pi RPC stdin on Windows |
| `d6301091e` | 2026-08-18 | fix(agent tasks): stop NUL bytes wedging tasks |
| `3dc87b669` | 2026-08-18 | fix(agent tasks): sanitize failure diagnostics |

**影响评估**：3 个都是 agent/daemon 修复，不涉及 KB 相关文件，预计无冲突。
## 2026-11-15 — v0.7.1 → v0.9.0

- **范围**：`v0.7.1..v0.9.0`（509 commits，3364 文件，+313k/−71.7k，61 对新 migration 595–656）
- **上游版本**：v0.7.1 → v0.7.2 → v0.8.0 → v0.8.1 → v0.8.2 → v0.9.0
- **重放**：52 个 fork commit，跳过 2 个（侧栏红点徽标及其测试修复——上游 rail 自带未读徽标，已取代）

### 结构变化（不是文本冲突）

| 变化 | 影响 | 处理 |
|------|------|------|
| `app-sidebar.tsx` / `plugin-nav-items.ts` 路线被删除 | KB 导航没地方挂 | `knowledge` 归入 `team` 空间，入口移到 `panels/team-panel.tsx` 的 Resources 区；删除 `plugin-nav-items.ts` |
| `spaces.ts` + `route-icons.ts` + `locales/parity.test.ts` 新检查 | 页面不注册就红 | 在 `spaces.ts`、`route-icons.ts` 注册；`use-root-model.ts` 补命令栏关键词 |
| locales 拆成每语言一个 `<locale>.ts`，新增 ru/es | KB 命名空间要重注册 | 8 个语言模块注册 `knowledge`，新增 `ru/knowledge.json`、`es/knowledge.json`（ru 带 few/many 复数） |
| `@multica/ui/icons` 取代 lucide-react，且无 Library 字形 | KB 视图与桌面 server-switcher 编译失败 | 迁移到产物图标集；Library→BookOpen、Braces→Code、Brackets→Link2、ChevronsDownUp→ChevronUp |
| `CollectionPageHeader` 去掉 description 槽位 | KB 页头多传一个 prop | 去掉；ref 已由 BranchPicker 呈现 |
| UI Lab 删除、knip 阻断、`test/electron-guard` 守卫 | 验证矩阵与桌面测试要适配 | ui-lab 随笔消失；fork 测试补 electron / electron-updater mock |

### 冲突文件（merge-tree 预演与实测一致）

- 语言包：`locales/index.ts`（取上游）、6 个 `layout.json`（两边取并集，修掉合并产生的 JSON 语法错误）
- API 追加区：`schemas.ts`、`schemas.test.ts`（两边保留；测试块被插进上游 `describe` 中间，补回闭合）
- 桌面：`main/index.ts`（两边保留）、`daemon-manager.ts`（取上游新的 `createDaemonQuitHandler` 结构，把 `isUpdateInstallInProgress` / `isUpdateReadyToInstall` 守卫搬进新的 before-quit 包装）、`update-notification.tsx`
- 后端/文档：`workspace.go`（结构体字段取并集）、`environment-variables{,.zh}.mdx`、`docker-compose.selfhost.yml`（两边保留）
- 搜索：`search-command{,.test}.tsx`（取上游；关键词注册点已移到 `use-root-model.ts`）

### 验证

- `pnpm typecheck` 9/9、`pnpm lint` 0 error、`pnpm knip` 通过（仅配置提示）
- 测试：core 3208 / views 8180 / desktop 948 / web 410 / ui 458 / docs 30 全绿（并行跑时 ui、web 偶发超时，单包跑稳定）
- `make test`：仅 `internal/daemon/execenv` 6 个用例失败，原因同前——上游需要 `git merge-tree --merge-base`（Git ≥ 2.40），本机 Apple Git 2.39.5
- 环境：`pnpm install`（catalog 大改）、Docker Desktop + `make db-up`、`apps/web/.next` 需清一次（旧路由类型残留）
