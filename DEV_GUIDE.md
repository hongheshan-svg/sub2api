# sub2api 项目开发指南

> 本文档记录项目环境配置、常见坑点和注意事项，供 Claude Code 和团队成员参考。

## 一、项目基本信息

| 项目 | 说明 |
|------|------|
| **上游仓库** | Wei-Shaw/sub2api |
| **Fork 仓库** | hongheshan-svg/sub2api |
| **技术栈** | Go 后端 (Ent ORM + Gin) + Vue3 前端 (pnpm) |
| **数据库** | PostgreSQL 16 + Redis |
| **包管理** | 后端: go modules, 前端: **pnpm**（不是 npm） |

## 二、本地环境配置

### PostgreSQL 16 (Windows 服务)

| 配置项 | 值 |
|--------|-----|
| 端口 | 5432 |
| psql 路径 | `C:\Program Files\PostgreSQL\16\bin\psql.exe` |
| pg_hba.conf | `C:\Program Files\PostgreSQL\16\data\pg_hba.conf` |
| 数据库凭据 | user=`sub2api`, password=`sub2api`, dbname=`sub2api` |
| 超级用户 | user=`postgres`, password=`postgres` |

### Redis

| 配置项 | 值 |
|--------|-----|
| 端口 | 6379 |
| 密码 | 无 |

### 开发工具

```bash
# golangci-lint（CI 固定 v2.14.0，见 backend-ci.yml；本地建议装同一版以免版本差异带来的噪音）
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0

# pnpm (前端包管理)
npm install -g pnpm
```

## 三、CI/CD 流水线

### GitHub Actions Workflows

| Workflow | 触发条件 | 检查内容 |
|----------|----------|----------|
| **backend-ci.yml** | push（仅 main）, pull_request，或手动 `workflow_dispatch` | 单元测试 + 集成测试 + golangci-lint v2.14（含 gosec）+ 部署脚本检查（`shell`，ubuntu） |
| **apple-container-ci.yml**（fork） | push（仅 main）/ pull_request 且改动 `deploy/apple-container.sh`、`deploy/tests/apple-container-test.sh`、`deploy/tests/fixtures/**`，或手动 `workflow_dispatch` | Apple container 脚本测试（macos-15） |
| **security-scan.yml** | push（仅 main）, pull_request, 每周一，或手动 `workflow_dispatch` | govulncheck + pnpm audit（按 `.github/audit-exceptions.yml` 豁免）；gosec 不在这里，由 backend-ci 的 golangci-lint 跑 |
| **release.yml** | tag `v*`，或手动 `workflow_dispatch`（输入已存在的 tag，可选 `simple_release`） | 构建发布（PR 不触发） |

> **触发范围（fork）**：`push` 只在 `main` 上触发，分支上的改动靠 `pull_request` 跑 CI——只推分支不开 PR 不会有 CI。上游这两个事件都不设过滤，每个 PR 会跑两遍；同步上游时如果 workflow 的 `on:` 段冲突，保留 fork 的写法。
>
> **手动补跑（fork）**：`backend-ci.yml` 和 `security-scan.yml` 带 `workflow_dispatch`。main 上某个提交漏跑了 CI（例如 Actions 被停用期间的 push，重新启用后不会补跑）时，用 `gh workflow run backend-ci.yml --ref main`、`gh workflow run security-scan.yml --ref main`，或在 Actions 页点 Run workflow。`--ref` 也可以填分支或 tag，但跑的是该 ref 上的 workflow 文件，早于这次改动（不带 `workflow_dispatch`）的分支 / tag 触发不了。

### CI 要求

- Go 版本必须是 **1.27.5**：三个 workflow 都用 `go-version-file: backend/go.mod` 取版本，随后硬断言 `go version | grep -q 'go1.27.5'`。升级 Go 时要同时改 `backend/go.mod`、`backend-ci.yml`（两处）、`release.yml`、`security-scan.yml` 里的这句断言，**以及三个 Dockerfile 里的 Go 构建镜像**（`Dockerfile` / `deploy/Dockerfile` 的 `ARG GOLANG_IMAGE`、`backend/Dockerfile` 的 `FROM golang:`）。前者漏了 CI 会在版本校验步骤直接失败；**后者漏了 CI 不会报，而是等到有人用这些 Dockerfile 构建时才失败**（`go.mod requires go >= X (running Y; GOTOOLCHAIN=local)`）。
- 前端使用 `pnpm install --frozen-lockfile`，必须提交 `pnpm-lock.yaml`
- **`shell` job 跑在 ubuntu，与上游不同**：上游把它放在 `macos-15`，但 macOS arm64 托管 runner 常因容量不足排不到（注解 `The job was not acquired by Runner of type hosted even after multiple attempts`，0 步骤、约 15 分钟后 cancelled，整个 CI 判失败）。fork 把需要 macOS 的 Apple container 检查（BSD `stat -f`、macOS 自带 bash 3.2）拆到 `apple-container-ci.yml`，按路径触发。同步上游时如果 `backend-ci.yml` 的 `shell` job 冲突，保留 fork 的 ubuntu 版本；上游如果在这个 job 里新增脚本，可移植的加到这里，依赖 macOS 的加到 `apple-container-ci.yml`。

### 本地测试命令

```bash
# 后端单元测试
cd backend && go test -tags=unit ./...

# 后端集成测试
cd backend && go test -tags=integration ./...

# 代码质量检查
cd backend && golangci-lint run ./...

# 前端依赖安装（必须用 pnpm）
cd frontend && pnpm install
```

### 发版流程与 Release Notes 规范

**触发**：推送 `v*` tag 触发 `release.yml`，它会：①**校验 tag 指向的 commit 里 `backend/cmd/server/VERSION` 已等于 tag 版本号**，不相等直接报错停止（`release_matrix.py plan`）；②构建前端；③通过 **GoReleaser** 构建多架构镜像推送到 **GHCR**（`ghcr.io/<owner>/sub2api`，Docker Hub 仅在配了 `DOCKERHUB_USERNAME` secret 时才推）；④**GoReleaser 自动创建一个已发布（非草稿）的 GitHub Release**，标题 `Sub2API X.Y.Z`、并附构建产物归档。**所以发版要先把 VERSION 改动合进 main，再给那个 commit 打 tag；无需手动创建 Release。**

> ⚠️ **发版顺序从 v0.3.24 起改变**（随 upstream v0.2.27 #9211 合入）：以前是「先打 tag → `sync-version-file` job 发版后自动往 main 补 `chore: sync VERSION to X [skip ci]`」，upstream 已删掉这个 job，改为发版前校验。原因：源码构建（`go build`、源码归档、不带 `.git` 的 Docker 构建）直接读这个文件，tag 上的 VERSION 必须就是发版版本。**还按老顺序先打 tag，`release.yml` 第一步就会失败。**

也可以在 Actions 页手动 `workflow_dispatch` 触发（无需重新推 tag）：输入已存在的 `tag`（如 `v1.0.0`），可选勾选 `simple_release`（仅构建 x86_64 GHCR 镜像，跳过其余产物）——用于给已打好的 tag 重跑失败的发布，或临时出一个精简镜像。重跑 **v0.3.23 及更早的旧 tag** 时（那些 tag 上的 VERSION 还是旧值，靠发版后自动补提交），要勾选 `allow_version_mismatch` 跳过版本校验（只出 warning，按 tag 版本构建）；推 tag 触发的发布不能跳过。

```bash
# 在已同步的 main 上发版（fork 版本号独立于上游且领先，见「坑 12」；下面的 v0.1.X 只是占位）

# ① 先把 VERSION 改成新版本，走 PR 合进 main（CI 绿后合并）
git checkout -b chore/version-0.1.X origin/main
printf '0.1.X\n' > backend/cmd/server/VERSION
git commit -am "chore: bump VERSION to 0.1.X"
git push -u origin HEAD && gh pr create --fill   # 合并后：
git checkout main && git pull --ff-only
cat backend/cmd/server/VERSION                 # 必须等于 0.1.X，否则 release.yml 会失败

# ② 再给这个 main commit 打 tag
# ⚠️ 必须用 -f：git fetch upstream --tags 会在本地留下指向「上游同名 commit」的
#    v0.1.X tag，普通 git tag -a 会「already exists」静默失败，随后 push 会把
#    上游那个错的 commit 当发版目标。-f 强制把 tag 移到 fork main。
git tag -f -a v0.1.X main -m "v0.1.X"
git push origin v0.1.X --force        # 触发 release.yml
# 校验 tag 指向 fork main（而非上游 commit）：两者必须相等
git ls-remote origin 'refs/tags/v0.1.X^{}' | awk '{print $1}'
git ls-remote origin refs/heads/main    | awk '{print $1}'
```

**`release.yml` 会自动创建已发布的 GitHub Release**（GoReleaser，见 `.goreleaser.yaml` 的 `release:` 段）——但 body 是通用模板（`> AI API Gateway Platform…` + tag 消息 + 安装/文档页脚），标题为 `Sub2API X.Y.Z`。**所以发布后需用 `gh release edit` 把 body 覆盖为规范 Release Notes**（标题保持自动的 `Sub2API X.Y.Z`，不要改成 `gw-link`；“gw-link” 品牌写在 notes 正文开头的引用块里）。

**Release Notes 规范（以 [v0.1.139](https://github.com/hongheshan-svg/sub2api/releases/tag/v0.1.139) 为基准）**：

1. **本仓库改动（fork）** —— 按 `新功能 / 修复优化 / 文档` 分类，每条带 PR 链接。
2. **同步上游** —— 若本次合并了 upstream，**必须附上所同步的 upstream 版本的官方 release notes 原文**（注明上游版本号 + 链接）。取法：
   ```bash
   gh release view v0.1.X --repo Wei-Shaw/sub2api --json name,body --jq '.body'
   ```
3. **安装** —— GHCR `docker pull` 命令。
4. **完整对比** —— `compare/v0.1.<prev>...v0.1.X` 链接。

```bash
# tag 推送、release.yml 跑完后，把自动生成的 Release body 覆盖为规范 notes
# （GoReleaser 已创建好该 Release，所以是 edit 而非 create；不要改标题）
gh release edit v0.1.X --notes-file notes.md
```

> 历史说明：早期 `release.yml` 不创建 Release、需手动 `gh release create --title "gw-link v0.1.X"`；现已改为 GoReleaser 自动创建，故流程改为 `gh release edit` 覆盖 body。

### 发版记录

> 仅记录关键信息，完整 Release Notes 见 [GitHub Releases](https://github.com/hongheshan-svg/sub2api/releases)。新发版在表头下追加一行。

| 版本 | 日期 | 同步上游 | 上游提交 | PR | Merge commit | 冲突处理 |
|------|------|----------|---------|----|--------------|----------|
| v0.3.29 | 2026-12-22 | v0.2.31 → v0.2.32 | 33 | #162（同步）；#163（VERSION） | `998890b2d` | #162 7 处：`VERSION`（取 ours）；Bedrock 映射（`domain/constants.go` 及测试、`bedrock_request.go`、前端 `useModelWhitelist.ts`）保留 fork 5.5 / Fable / Mythos 的地区推理配置文件（默认 `us.`，按区域切 eu / jp / au，其余 global），**没有**跟随上游把 Sonnet 5.5 改为固定 `global.`；Opus 5.6 / Sonnet 5.6 采用上游的 `global.` 默认，另新增 `claude56BedrockGeoPrefix`：显式地区前缀 5.6 ID 在美国以外区域改走 global；`output_config.effort` 保留范围为 5.5 全系 + 5.6，并采用上游 `null` 判断；`frontend/package.json` 把上游 parse5 override 并入 fork 已有的 `pnpm.overrides`，lockfile 用 pnpm 9.15.9 重新生成（parse5 7.3.0 → 8.1.1）。无 migration。本地 `-tags=unit` 的 `graceful` 包 `TestGracefulSupervisor_FailedUpgradeAndCorruptedBinaryKeepBlueWorkerAlive` 在 macOS 上必失败（main 上同样失败，Mach-O 预检），Linux CI 通过。tag 打在 `43a48ef02`（#163 合并后），`release.yml` 校验通过，GHCR amd64 / arm64 均已发布。**行为变化**：新增 Claude Opus 5.6 / Sonnet 5.6 及定价；组合分组无可用账号的 503 可用错误透传规则改写；Kimi / 智谱 / MiniMax 模型与兜底价补齐（`kimi-k2.7-code` 兜底价上调、`kimi-k3` 启用缓存写入计费）。 |
| v0.3.28 | 2026-12-21 | v0.2.30 → v0.2.31 | 103 | #159（同步）；#160（VERSION） | `eb78a3370` | #159 10 处：`VERSION`（取 ours）；`cmd/server/main.go` 采用上游 Supervisor / Worker 启动流程，fork 的 `CleanupLegacyInvoiceFiles` 放在开始监听之前；`wire.go` / `wire_gen.go` 的 `Application` 同时保留上游 `Lifecycle` 与 fork `SettingRepository`（重新生成时 `go run wire@v0.7.0` 会往 `go.sum` 多写 8 行工具依赖，需还原）；`bedrock_stream.go` import 两边保留；`gateway_upstream_response.go` 保留 fork 的 gjson 按需解析，并入 `MarkClaudeRefusalPayload`；`web/embed_on.go` 采用上游缺失 `/assets/*` 返回 404 + no-store，SPA 路由仍走 fork 的 `serveIndexHTMLForPath`；3 个测试文件两边都保留。migration `253_group_image_price_8k.sql`（`groups` 加可空列）。tag 打在 `5e0dcd3f3`（#160 合并后），`release.yml` 校验通过，GHCR amd64 / arm64 均已发布。**行为变化**：Unix 默认改为常驻 Supervisor + Worker 子进程（`SUB2API_NO_SUPERVISOR=1` 回退单进程）；`glm-5.4` / `glm-5.3-flashx` 兜底价按官方价上调；独立生图倍率在按 token 计费时只作用于图片 token；OpenAI 非流式 SSE 确定性客户端错误由 502 改为 400；粘性会话在转发失败后回滚试探性绑定；`/v1/models` 遵守渠道定价限制。 |
| v0.3.27 | 2026-12-18 | v0.2.29 → v0.2.30 | 99 | #155（同步）；#156（Kiro 断连计费）；#157（VERSION） | `bbdd6de93` | #155 5 处：`VERSION`（取 ours）；`gateway_handler.go` / `gemini_v1beta_handler.go` 保留 fork 的 `h.newFailoverState` 与 `upstreamPinger.pause()`，并入上游 `fs.SetBoundAccountID` 与 `nonStreamDrain.noteForward`；`ChannelsView.vue` / `UsageTable.spec.ts` 两边都保留。另外上游新增的 `gateway_video_read_test.go` 调 `NewGatewayHandler` 要多传一个 `nil`（fork 的 Kiro 参数）。无 migration，无依赖变化。tag 打在 `75df96060`（#157 合并后），`release.yml` 校验通过，GHCR amd64 / arm64 均已发布。**行为变化**：非流式请求在客户端断开后继续等上游完成并计费，期间占用并发槽位，`gateway.non_stream_client_disconnect_timeout` 默认 1800 秒，`0` 恢复断开即取消；Kiro 有自己的 `http.Client`，不走共享 transport，所以 #156 在 `kiro_gateway_service.go` 单独接入（受 Kiro 自身 10 分钟超时限制，流式不变，未用真实账号验证）；新增 `/v1/files` 与 `video_read` 桥接，`gateway.codex_video_read_bridge_enabled` 默认关。 |
| v0.3.26 | 2026-12-12 | v0.2.28 → v0.2.29 | 23 | #152（同步）；#153（VERSION） | `c23bfda7f` | #152 6 处：`VERSION`（取 ours）；`Dockerfile` / `deploy/Dockerfile` 的 `ARG GOLANG_IMAGE` 取上游 `golang:1.27.5-alpine`，`ARG ALPINE_IMAGE` 保留 fork 的 `alpine:3.24`（上游仍是 3.21 / 3.20）；`README.md` / `README_CN.md` / `README_JA.md` 保留 gw-link 条目，随上游删除 CCTK（上游同时删了 `cctk.jpg` / `modelflare.png`）。Go 1.27.4 → 1.27.5（GO-2026-7052，`golang.org/x/net` v0.64.0），`go.mod`、4 处 CI 断言、`backend/Dockerfile` 由上游一起改好。本次没有改到 kiro 文件。无 migration，无新配置项。tag 打在 `80d8c739a`（#153 合并后），`release.yml` 校验通过，GHCR amd64 / arm64 均已发布。**行为变化**：新增 GPT-6.3 Astra（拒绝 `none` / `minimal` 推理强度，分组 `max_reasoning_effort` 覆盖持久推理和 WS `configuration_update`）；OpenAI 推理强度 `max` 默认原样保留，只有 gpt-5～gpt-5.5 归一化为 `xhigh`；API Key 账号可选「忽略上游 default 档位降级」（默认关，仅自定义中转地址）；OpenAI OAuth 自动用卡可分 5h / 7d 窗口触发；模型映射 / 透传下的模型级冷却按实际转发模型生效。 |
| v0.3.24 | 2026-12-02 | v0.2.26 → v0.2.27（含 v0.2.27 之后合并的 #9162 simple 模式分组隔离） | 88 | #147（同步）；#148（VERSION） | `6fa7f547a` | #147 2 处：`VERSION`（取 ours）；`gateway_service.go` 的 `GetSchedulablePlatforms`——保留 fork 的 `modelsListCache` 缓存包装（`233d47126`），账号来源改用上游新的 `listModelCatalogAccounts`（simple 模式开分组隔离时只列未分组账号）。另有 1 处自动合并后测试不过：上游新测试 `content_moderation_account_gate_test.go` 断言 Anthropic 流内错误只有 `data:` 行，fork 带 `event: error` 行（Claude Code 按 event 名分发），改断言。本次没有改到 kiro 文件。**首次按新发版流程**（上游 #9211）：先 #148 把 VERSION 合进 main，再给 `08cfebe74` 打 tag，`release.yml` 校验通过；`sync-version-file` job 已不存在，main 上不再有 `chore: sync VERSION` 提交。无 migration，`golang.org/x/image` 0.41 → 0.45。新配置项 `gateway.retry_after_max_seconds`（默认 300）。**行为变化**：Gemini 4 Argon / Carbon 改正式价（输入、输出、缓存读取单价翻倍）；内容审计可配置排除账户，配置后审计推迟到选号之后，被拦截请求已占的 RPM / 预占额度 / 并发槽不回滚；429/503 限流与号池冷却返回 Retry-After；OpenAI 上游 HTTP/2 出字前连接重置同账号重试一次（上游可能重复计费）；Responses→Anthropic 开 thinking 且未指定 `max_output_tokens` 时 `max_tokens` 抬到 budget+1000；客户端可见 failed 事件不再带安全审查详情；Antigravity system 消息保留原位（cache_read 占比上升）；Codex 配置模板沙箱联网改为 `[sandbox_workspace_write] network_access = true`。 |
| v0.3.23 | 2026-11-30 | 无（上游仍是 v0.2.26） | 0 | #145（Alpine 3.24）；#144（文档） | `f8958cbaa` | 无冲突。fork：#145 `Dockerfile`、`deploy/Dockerfile`、`Dockerfile.goreleaser` 的 `ARG ALPINE_IMAGE` 从 `alpine:3.21`（2026-11-01 已结束支持）改为 `alpine:3.24`，与 `postgres:18-alpine` 的基础镜像（3.24.4，pg_dump / psql / libpq 从这里拷）一致；`backend/Dockerfile` 用 `golang:1.27.4-alpine`，不涉及。发版镜像实际由 `Dockerfile.goreleaser` 构建（`release_matrix.py` 拷贝），这个文件来自上游，以后同步在这一行冲突时保留 3.24。本地用 `Dockerfile.goreleaser` 构建 arm64 镜像验证：`/etc/alpine-release` 3.24.4，运行时依赖都装上，`sub2api --version`、pg_dump / psql 18.7、curl 可用，对临时 Postgres 跑 `pg_dump -Fc` 和 `psql` 成功。生产 0.3.22 → 0.3.23 后在 `sub2api` 容器里用应用的 `DATABASE_*` 配置对生产库跑 `pg_dump --schema-only` 成功。无 migration，无新配置项。**行为变化**：无（只换运行时基础镜像）。 |
| v0.3.22 | 2026-11-30 | v0.2.25 → v0.2.26（含 tag 之后的 `chore: sync VERSION to 0.2.26`） | 152 | #143（同步） | `2f7372357` | #143 10 个文件冲突：`VERSION`（取 ours）；`service/wire.go` 的 `ProvideAccountUsageService` 两边各加了一个参数，fork 的 `proxyRepo` 和上游的 `opsService` 都留，`wire_gen.go` 重新生成；`antigravity/request_transformer_test.go` 两边各加测试（fork Claude 5.5 按 effort 选档、上游并行工具结果夹文本），都留；`gateway_thinking_filter_precheck_test.go` 只是注释冲突，取上游（子进程隔离写法两边一致）；`CreateAccountModal.vue` / `EditAccountModal.vue` 上游改用 `HelpTooltip`，保留 fork 的 kiro 混合调度提示文案（`kiroMixedSchedulingTooltip`）；`UsageTable.vue` 采用上游的 `response_model` 两行显示，最后一个分支保留 fork 的 `hiddenUpstreamModelTitle` title，`UsageTable.spec.ts` 两边用例都留；`AccountsView.sparkShadow.spec.ts` 取上游断言。本次没有改到 kiro 后端文件。本地 golangci-lint v2.15 报 3 处 errcheck（`case <-ch:`，main 上已有），CI 的 v2.14 不报，属于版本差异。无 migration，无新配置项。**行为变化**：Antigravity `QUOTA_EXHAUSTED` 429 立即冷却并换号，不再在同一账号上退避重试；智谱过载 429 改为秒级冷却；原生 Anthropic 流保留 `message_start` 已上报的 `output_tokens`；Chat→Responses 流因 length 截断时以 `response.incomplete` 收尾；渠道可选向用户展示实际响应模型（使用记录显示 `↳ response_model`）；管理端使用记录可加用户名列；代理列表显示出口 IP 和最后检测时间；风控中心记录图片安全系统拒绝；Kimi K3.1 Pro 识别与参考定价；第三方首次登录建号表单不再随全局邮箱验证开关隐藏验证码；上游「更新前必须校验 checksum」（#7672）合入后又被上游 revert，最终行为不变。 |
| v0.3.21 | 2026-11-24 | v0.2.24 → v0.2.25（含 tag 之后的 `chore: sync VERSION to 0.2.25`） | 15 | #141（同步）；#140（文档） | `7cbe57b9f` | #141 1 处：`VERSION`（取 ours）。另有 1 处自动合并后测试不过：上游把账号名提示框放进 flex 行、去掉 `self-start`，却没改 `AccountsView.sparkShadow.spec.ts` 的断言（上游自己也挂；不在 CI 关键 vitest 列表里，只有全量 vitest 抓得到），改为断言 `-ml-1`。本次没有改到 kiro 文件。无 migration，无新配置项。**行为变化**：API Key 账号请求头覆写支持 `{{user_id}}` / `{{api_key_id}}` / `{{group_id}}` / `{{request_id}}` 身份上报变量；账号名称 / 备注可从上游分组同步（自动同步按账号开关，默认关闭）；`/v1/sub2api/billing` 支持 `include=group`；OpenAI 透传模式应用错误透传规则，`invalid_encrypted_content` 与上下文超长错误保留结构化字段；compact 流式响应的上游过载错误改写为可重试；gorilla/websocket 升级修复 GO-2026-6278。 |
| v0.3.20 | 2026-11-20 | v0.2.23 → v0.2.24（含 tag 之后的 `chore: sync VERSION to 0.2.24`） | 110 | #139（同步）；#138（测试）；#137（文档） | `d550d0326` | #139 3 处：`VERSION`（取 ours）；`gateway_request.go`——上游把请求解析改成对根对象只遍历一次（`scanGatewayRequestRoot`），fork 的 `thinking.type` 转小写、去空白和 `budget_tokens` → effort 兜底在新写法上重新接入，扫描结构加 `thinkingBudget` 字段，取值规则与 `gjson.Get` 一致（取第一个能解析出该子键的 `thinking`）；`openai_reasoning_effort_policy_test.go` 两边都留。另有 1 处自动合并后测试不过：上游新增的 `gateway_request_scan_equivalence_test.go` 拿新解析器和一份旧的逐字段解析器对比，那份旧解析器是上游旧代码的拷贝、没有 fork 逻辑，补上后加了 budget_tokens 用例（30 秒 fuzz 约 22 万次一致）。上游调度缓存序列化时去掉展开的 `Groups`、只留 `AccountGroups`，核对过 fork 的 kiro 代码不读 `account.Groups`；本次没有改到 kiro 文件。fork：#138 上游 `TestFilterThinkingBlocksSignedHistorySkipsDecode`（`AllocsPerRun`）在 CI 上被泄漏的 `ContentModerationService` worker 干扰（实测 31 次），改为在子进程里单独跑，隔离后实测 0 次。无 migration，API Key 认证快照仍为 v28，无新配置项。**行为变化**：上游安全修复 GHSA-p3r4-jcm3-2hph——请求体（含嵌套字段）、WebSocket 帧或 multipart 表单里同名字段重复声明时返回 400 / 关闭连接，所有网关入口都生效（kiro 走 `/v1`，同样受约束）；`/v1/embeddings`、`/v1/alpha/search`、`/v1/systemone`、Codex `alpha/search` 的纯文本请求体上限改在分组中间件阶段生效；Codex alpha/search 的工具级 403 不再暂停 / 禁用 OpenAI OAuth 账号；OpenAI 上游请求超时会换号；ChatGPT OAuth 账号不再调度到非 OpenAI 模型；Antigravity 一次请求的裸 429 最多冷却一个账号；Claude Code 上下文压缩请求按 5 分钟缓存 TTL 写入；anthropic 分组的 `/v1/models` 会列出长上下文模型变体。 |
| v0.3.19 | 2026-11-18 | v0.2.22 → v0.2.23（含 tag 之后的 `chore: sync VERSION to 0.2.23`） | 32 | #135, #136（同步）；#134（文档） | `6ffee132a` | #135 1 处：`billing_inflight_reservation_test.go` 取上游——`TestInflightEstimate_AccountMappingNoDBAndBoundedMemory` 改为在子进程里单独跑，替换 fork 原来的多次采样取一次干净结果（两者都是为了排除其他测试的后台 goroutine 对 HeapAlloc 的干扰）。fork 补：上游 `2d20707f1` 改了「强制 Ultra Fast」提示文案（去掉 `service_tier=ultrafast`），没改 `groupsOpenAIFast.spec.ts` 的断言；这个 spec 不在 CI 关键 vitest 列表里，只有全量 vitest 抓得到，改为断言新文案。上游改到、fork 也改过的文件自动合并后逐个核对过：`openai_gateway_request_body.go`（thinking 预算换算 effort）、`pricing_service.go`（Claude 点号版本号归一化）、`useModelWhitelist.ts`（kiro 列表 / 预设、Bedrock `us.`）、`UseKeyModal.vue`、`channel/types.ts`、`ChannelsView.vue`、`overview.ts` 文案，fork 部分都在。#136 1 处：`VERSION`（取 ours）；fork 改过的 `gateway_service.go` / `gateway_upstream_response.go` 自动合并。上游新的缓存写入计费（5m / 1h 明细之和小于总量时差额按 5m 补计、TTL 覆盖以总量为准）核对过不影响 Kiro：上游真实值没有 5m / 1h 明细，补计后等于全按 5m，与旧的「无明细按 5m」相同；本地模拟兜底保证 5m + 1h 等于总量，没有差额。1 个 migration：`252_channel_pricing_ultrafast_multiplier.sql`（`channel_model_pricing` 加 1 列，可空，CHECK 只要求大于 0，幂等，不碰平台约束）。**行为变化**：新增 GPT-6.2 Sol / Astra（Ultra Fast 在 2027-03-01 00:00 太平洋时间前 3 倍、之后 6 倍；超过 272K 按长上下文计费；Ultra Fast 按套餐放行，Pro 200 只有 Sol、Pro 500 两个都有）；渠道定价可单独设 Ultra Fast 倍率（为空沿用模型默认）；缓存写入计费修正——明细之和小于总量的差额按 5m 补计、OpenAI 网关走 Anthropic 原生路径的 1h 写入按 1h 价、协议互转保留 5m / 1h 明细，相关请求费用可能变高；OpenAI 流式请求首次输出前空闲超时换号重试 1 次（与首次输出超时共用额度），空闲计时每收到上游数据就重置；Kiro 计费不变；API Key 认证快照仍为 v28。 |
| v0.3.18 | 2026-11-17 | v0.2.21 → v0.2.22 | 186 | #130, #133（同步）；#131, #132（Kiro 混合调度）；#129（文档） | `0ef0a5be4` | #130 13 个文件冲突：`gateway_upstream_response.go` 两边各做了「原样转发的 Anthropic 流事件不整体解码」（fork `233d47126` / 上游 `sseEventNeedsJSONParse`），先走上游快路径，放行不了的事件再走 fork 的 gjson 取字段（Claude Code 空 delta 保活要跟踪 `content_block_*`），写出用上游的 `reverseToolNamesIfPresentString` + `io.WriteString`；`scheduler_snapshot_service.go` 上游回源改为 `ListModelAvailabilityCandidates`（缓存整个配置池，含冷却账号，读取时按 `IsSchedulable()` 过滤），保留 fork 的 `mixedSchedulingPlatforms` / `isMixedScheduledAccount`；`web/embed_on.go` / `embed_test.go` fork 按路由渲染、不发 ETag，四条响应路径换成上游的 `applyHTMLNoCacheHeaders`，去掉上游的 304 用例；`ChannelsView.vue` 取上游（`bedrock_cc_compat` 只读 anthropic 分区、关闭时显式发 `false`；fork 原写法读所有分区，多平台渠道里关不掉）；`deploy/Dockerfile` 保留 alpine 3.21；其余是两边同改（取上游）或两边各加（都留）。另有 2 处自动合并后不过：上游新测试调 `NewAccountUsageService` 补 fork 的 `kiroQuotaFetcher` / `proxyRepo`；上游 `writeGatewayErrorResponse` 在 SSE 已开始后用 gin `SSEvent` 写 `event:error`（冒号后无空格），fork 等上游 ping（#111）的测试改为两种写法都算——实测只发一帧。#133 2 处：`VERSION`（取 ours）；`apiKeyAuthSnapshotVersion` 取上游 28（fork 快照字段与上游一致，无需另加）。fork：#131 `schedulerSnapshotTagKeys` 给 anthropic mixed bucket 加读 kiro 平台修订号（此前混入的 kiro 账号 `SetAccount` 后，进程内快照最长约 10 秒不失效）；#132 `DiagnoseModelAvailabilityForPlatform` 的账号池改用 `mixedSchedulingPlatforms` / `isMixedScheduledAccount`，计入混入的 kiro 账号。2 个 migration：`251_group_usage_rollup_nonblocking_build.sql`（`usage_group_rollup_state` 加 3 列、4 个函数 `CREATE OR REPLACE`，`lock_timeout = 5s`）、`251_group_force_openai_ultrafast.sql`（`groups` 加 1 列），同号不同名是上游自己的写法，均幂等、不碰平台约束。**行为变化**：Vertex 多区域（us / eu）请求按默认定价乘 1.1；GPT-6.1 Sol 的 Ultra Fast 倍率 2 → 6；排队 / 并发等待 ping 发出后的错误改为流内 `error` 事件（`concurrency.ping_interval=0` 可关闭 ping）；首页 HTML 缓存头改为 `no-cache, no-store, must-revalidate` 并加 CDN 相关头；Claude 账号测试默认模型改为 `claude-sonnet-4-6`；混入 anthropic 分组的 kiro 账号计入 404 / 503 判断；API Key 认证快照升到 v28。 |
| v0.3.17 | 2026-11-12 | v0.2.20 → v0.2.21（含 v0.2.21 之后的 `chore: update sponsors`） | 83 | #124, #125（同步）；#126（Go 1.27.4）；#127（全项目审计）；#128（CI）；#123（文档） | `a6ac907b0` | #124 无冲突。#125 7 处：`VERSION`（取 ours）；`domain/constants.go` / `constants_test.go` / `useModelWhitelist.ts`——上游新增 Fable 5.2 / Mythos 5.2 的 Bedrock 默认映射用不带前缀的 ID，正好落在 fork 把 Fable 5 / 5.1 改成 `us.` 前缀的几行上（#94），两个新模型沿用 fork 的 `us.`（AWS 模型卡片写明没有 In-Region 端点，只有 `us.` 和 `global.` 推理配置），上游新用例里断言裸预设的一行相应改掉；`payment_refund_test.go`（import）、`i18n/locales/{en,zh}/admin/settings.ts`（fork 回调查单确认与上游退款成功码都留）。fork 补提交 `e357a07b4`：上游把 `isClaude55SignedThinkingModel` 扩到 5.2，而 `AdjustBedrockModelRegionPrefix` 先判这个谓词，带 `us.` 的 5.2 模型在欧洲 / 东京 / 悉尼账号下会被改写成不存在的 `eu.` / `jp.` / `au.` 配置，改为先判 Fable 系列（`isBedrockFable5` 同时覆盖 Mythos 5.x）。#126：Go 1.27.3 → 1.27.4（GO-2026-6859，`net/http` 在 `MaxBytesReader` 超限时并发写响应头会 panic，govulncheck 从 11-11 起拦截；上游当时仍在 1.27.3），`go.mod`、4 处 CI 断言、3 个 Dockerfile 一起改。#127：JWT 用户缓存和设置值缓存不再缓存瞬时错误；通知标题 / 链接按字符截断；`last_used` 防抖窗口内不起协程，`/v1beta/*` 改为异步更新（改了与上游一致的 `api_key_auth_google.go`，以后同步可能冲突，保留 `touchLastUsedAsync`）；`/site-logo` 缓存解码结果；删除 `kiro.BuildListProfilesURL`、16 个文案键、`gw-link-logo.png` / `logos/anthropic.svg`；wire 指令固定到 `wire@v0.7.0` 并补 `go.sum`；`deploy/Dockerfile` 对齐（pnpm 9.15.9、`--frozen-lockfile`、alpine 3.21）；`push` 触发限定到 main。#128：CI / Security Scan 加 `workflow_dispatch`。2 个 migration：上游 `249_add_usage_logs_api_key_cost_index_notx.sql`（`CREATE INDEX CONCURRENTLY`；与 fork 已有的 `249_mcp_oauth.sql` 同号不同名，执行器按文件名判断，互不影响）、`250_openai_cache_write_ttl.sql`（`usage_logs` 加 2 列、4 张渠道定价表加 `cache_write_12h_price`），均幂等、不碰平台约束。**行为变化**：OpenAI 缓存写入拆成 30m / 12h 两档计费（GPT-5.6 / GPT-6 系列的 12h 写入未配置时按输入价 2.5 倍）；请求体内存预算未配置时取内存上限的 1/4（最低 1 GiB）；Fable 5.2 / Mythos 5.2 的 Bedrock 默认映射是 `us.` 前缀（与上游的裸 ID 不同），Kiro 模型清单未加 5.2；数据库故障期间设置沿用最后一次读到的值；`/gw-link-logo.png` 不再随前端发布；只推分支不开 PR 不再有 CI。 |
| v0.3.16 | 2026-11-09 | v0.2.19 → v0.2.20 | 107 | #119, #120, #122（同步）；#121（测试）；#118（CI）；#117（文档） | `b5f816a5e` | #119 3 处：`wire_gen.go` 用 wire v0.7.0 重新生成（只新增 MCPOAuth 装配，kiro / invoice 构造保留）；`package.json` 保留 fork 的 `pnpm` 块，只追加上游 `decode-uri-component` override；`pnpm-lock.yaml` 取 ours 后用 pnpm 9.15.9 重新解析（比上游少 `decode-uri-component`，fork 依赖树里没有这个包）。fork 补提交 `ef6156f0b` 把 `follow-redirects` override 升到 `<1.16.2`（GHSA-mrwp-f3q8-3g9p，CI `frontend-security` 拦截，与合并无关）。#120 7 处：RPM override 快照 4 个文件（`api_key_auth_cache*.go` / `user.go` / `billing_cache_service.go`）改用上游的 `UserGroupRPMOverrideGroupID`，删 fork 的 `UserGroupRPMOverrideChecked`（两者修的是同一个缺陷），快照版本取上游 27；`gateway_request.go` 保留 fork 的 `thinking.budget_tokens` → effort 兜底并加上游 `strings.Clone`；`package.json` / `pnpm-lock.yaml` 取 ours。另有 3 处自动合并后编译或测试不过：`bedrock_stream.go` 上游帧长度校验按二返回值写，fork 带缓冲池的 `Decode` 是三返回值；上游新测试 `custom_admin_key_statistics_test.go` 补 fork 的 `kiroQuotaFetcher` / `proxyRepo` 参数；`ccswitchImport.spec.ts` 跟上上游已改的默认模型。#121：上游 #8518 的两个进程级统计测试（`AllocsPerRun`、HeapAlloc）被 `ContentModerationService` 泄漏的约 4000 个 worker goroutine 干扰，在 CI 上不稳定，改为多次采样取一次干净结果；根因在上游，待提 issue / PR。#122 3 处：`VERSION`（取 ours）；`api_key_auth.go`（fork `touchLastUsedAsync` 与上游 `statusClientClosedRequest` 都留）；`ccswitchImport.spec.ts`（取上游 `gpt-6.1-sol`）。另有 1 处编译不过：上游删了 `extractMaxBytesError`，fork 独有的 `KiroCountTokens` 改用上游的 `handleRequestBodyReadError` + `requestBodyReadFailure`。1 个 migration：`249_mcp_oauth.sql`（3 张新表，`IF NOT EXISTS`，不碰平台约束）。**行为变化**：管理 MCP 默认关闭，配置 `mcp.public_url`（HTTPS）后才启用；`gateway.request_body_memory_budget_bytes`（默认 1 GiB，超出 503）、`gateway.request_body_read_timeout_seconds` / `downstream_write_timeout_seconds`（默认 120 秒，上传停滞返回 408）不写配置也生效——上游官方 notes 把前缀写成了 `security.`，以 `config.go` 为准；API Key 认证快照升到 v27。 |
| v0.3.15 | 2026-10-28 | v0.2.18 → v0.2.19（另含 v0.2.19 之后合并的 #7979） | 77 | #113, #115, #116（同步）；#114（Claude 点号模型名计费）；#112（文档） | `a69f2f6de` | #113 无文本冲突：上游受限管理密钥（#8319）的两个 `unit` 路由测试缺 fork `RegisterPaymentRoutes` 多出的 `*admin.InvoiceHandler` 参数（默认编译不编这两个文件，只有 `-tags=unit` 才发现），fork 补提交 `8b10046d4` 补参数，并加用例确认受限密钥访问发票管理接口返回 403。#115 1 处：`api_key_auth_cache_impl.go` 两边都把 `apiKeyAuthSnapshotVersion` 从 24 提到 25 但字段不同（fork `UserGroupRPMOverrideChecked`；上游分组 `image_count_billing`），**改为 26**，否则 v0.3.14 写入 Redis 的 v25 快照会被当成有效快照、把按张计费开关读成 false；另有 2 处自动合并后编译不过：上游 `fetchUpstreamModelListRequest` 返回值 3 → 4，fork Kiro 分支补 `nil`；上游新测试调 `NewAccountTestService` 补 fork 的 `*KiroGatewayService` 参数。#116 2 处：`VERSION`（取 ours）；`config.go` fork `max_rate_limited_account_switches` 与上游 `max_same_account_retries_gemini` 并存（字段 + 默认值）。fork：#114 `claude-` 开头的模型名计价时把点号换成连字符（此前 `claude-haiku-4.5` 在非 Kiro 路径落到 Haiku 3 价格，少收约 4 倍），使用记录的「模型不一致」判定忽略点号 / 连字符差异。迁移 247（`scoped_admin_api_keys` 表）、248（`groups.image_count_billing` 列），均幂等、不涉及平台约束。**行为变化**：旧的全权限 Admin API Key 不能再管理 `/settings/admin-api-key*`；`/admin/payment/*` 接入面板全局限流（含 fork 发票接口）；受限密钥（`adm_sc_`）访问发票、Kiro OAuth 等 fork 独有接口一律 403（未登记进 `adminaccess/catalog.go`）。 |
| v0.3.14 | 2026-10-24 | 不同步（仍为 v0.2.18） | 0 | #111（等上游时发 ping）；#110（文档） | `6261e1617` | 无同步、无冲突。fork：#111 `/v1/messages` 流式请求（Anthropic / Kiro / Antigravity 分组）在等上游响应期间，静默满 `gateway.upstream_wait_ping_interval`（默认 15 秒，0 关闭，5～60）后先回 200 SSE 头，再按间隔发 `event: ping`，避免 Cloudflare 120 秒读超时报 524；ping 字节不计入 `Writer.Size()`，只发过 ping 仍可换号（`handleStreamingResponse` 的换号条件从 `!Written()` 改为 `Size() < 0`）；首拍之后的错误响应转成流内 `event: error`。顺带修复 `handleStreamingAwareErrorWithCode` 的流内错误帧只有 `data:` 行、被 Anthropic SDK 丢弃的问题，上游测试同步改为新格式。**行为变化**：15 秒后才返回的错误不再带原 HTTP 状态码。未覆盖非流式请求、Gemini 分组和 OpenAI 系入口。无 migration。 |
| v0.3.13 | 2026-10-23 | v0.2.17 → v0.2.18 | 26 | #106, #107, #108（同步）；#109（Kiro 点号模型名计费）；#105（文档） | `8a73263f1` | #106 无冲突。#107 1 处：`frontend/package.json`（fork 的 `pnpm` 块含 `onlyBuiltDependencies`、`nanoid` override、`form-data` 写法，取 ours，只追加上游新增的 `follow-redirects@<1.16.1` override）；上游升了 `go.mod` 和 CI 断言却没升三个 Dockerfile，fork 补提交升到 `golang:1.27.3-alpine`（上游随后 #8275 做了同样的修复，#108 合并后无差异）。#108 分两次合入同一分支（10-22、10-23），3 处冲突：`VERSION`（取 ours）；`package.json` / `pnpm-lock.yaml`（取 ours，再按上游同样的改动把 dompurify 依赖、override、lock 版本与 integrity 从 3.4.14 提到 3.4.17，lock diff 与上游逐行一致）。上游 v0.2.18 的官方 notes 漏列了 #8305（Codex 出站身份 `codex-tui` → `codex_cli_rs`、按上游提示的等待时间重试）和 dompurify 3.4.17，fork 的 notes 补上了。fork：#109 Kiro 点号名（`claude-haiku-4.5`）请求的 `ForwardResult.Model` 还原成连字符名再计费（此前按 Haiku 3 的 $0.25/$1.25，实价 $1/$5），管理端使用记录合并只差点号 / 连字符的模型名。1 个 migration：上游 `246_enable_gemini_image_generation_groups.sql`（只 `UPDATE` gemini/antigravity 分组的生图开关，不碰平台约束）；composite 分组不在迁移范围内，未开开关的对 Gemini 生图返回 400。 |
| v0.3.12 | 2026-10-18 | v0.2.16 → v0.2.17 | 29 | #102（同步）；#104（易支付查单确认开关）；#101、#103（文档） | `04ffa9628`（重发） | **⚠️ 首发 `bb6e8eee6` 已撤回重发，见下方事故记录。** #102 4 处冲突：`VERSION`（取 ours）；Antigravity Claude 5.5 fork（#93）与上游各实现一遍——上游改为显式三档 ID `claude-{opus,sonnet}-5-5-{high,medium,low}`、基础 ID 默认映射到 `-high`、三档按基础价计费，`constants.go` / `claude_types.go` / `useModelWhitelist.ts` 统一取上游，删 fork 的 Antigravity「基础 ID → 基础 ID」预设和 `-thinking` 别名；保留 fork 的 `antigravityClaude55UpstreamModel`，改为接收请求模型：请求基础 ID 且映射到默认 `-high` 时按 `output_config.effort` 选档，映射目标仍是裸基础 ID（旧映射持久化的条目）时也选档，显式请求某档不改写；`payment_refund.go` 的 `finalizePendingRefundSuccess` 同时保留上游余额缓存失效与 fork 发票对账；`request_transformer_test.go` 两边都留。上游新增订单类型校验只认 `balance` / `subscription`，fork 无其他类型。无 migration。 |
| v0.3.11 | 2026-10-14 | v0.2.15 → v0.2.16 | 52 | #97, #98, #100（同步）；#99（发票 DI）；#96（测试）；#95（文档） | `77710ce72` | #97、#100 无冲突。#98 冲突：`VERSION`（取 ours）；Claude Haiku 5.5 fork（#91）与上游各实现一遍，重叠部分统一取上游（`pkg/claude`、`validateClaude55Request`、Responses 转换、计费/兜底价），删 fork 重复的 `validateHaiku55Request` / `applyHaiku55Thinking`、同名测试和白名单重复条目，保留 Bedrock / Kiro / 前端等 fork 独有部分；`GatewayHandler` 同时保留 fork 的 `maxRateLimitedSwitches` 与上游 `geminiCachedContentService`；`wire_gen.go` 因 fork 手写的发票 setter 与 wire 配置漂移，只能手工合入；`AccountUsageCell.vue` / `CreateAccountModal.vue` 保留 Kiro 分支 + 上游 Vertex API Key。fork：#99 把发票 4 个 setter 挪进 `ProvidePaymentService`，`wire_gen.go` 恢复为纯生成产物，以后同步遇到冲突直接重新生成；#96 两个高峰倍率测试固定 `PricingAt`（区间左闭右开，`23:59` 那一分钟必挂）。4 个 migration：上游 `242_group_i18n.sql`、`243`–`245_gemini_cached_contents*.sql`，均 `IF NOT EXISTS`，不碰平台约束。 |
| v0.3.10 | 2026-10-11 | v0.2.14 → v0.2.15 | 86 | #90（同步）；#91, #92, #93, #94（Claude 5.5 / Fable 模型支持）；#89（文档） | `f713c5dca` | #90 27 个文件冲突，主体是上游把平台列表收敛到 `domain/platforms.go` 平台清单：kiro 登记进清单（`Gateway: kiro`），新增 fork 专用的 `domain.IsCompositeMemberPlatform` 让组合分组继续不吸纳 kiro（`CompositePrecedencePlatformIDs` / `isConcreteRequestPlatform` / `concrete_platform` / composite route ent 校验），`schedulerSnapshotPlatforms` 单独追加 kiro；上游把调度快照的 `switch account.Platform` 改成 `switch {}`，fork 的 `case PlatformKiro:` 编译失败，改为布尔条件并前置；`platformCatalog.builtin.json` 重新生成；`domain/platforms_test.go`、`service/platform_list_test.go` 基准补 kiro（只有 `-tags=unit` 能抓到）。fork：#91 Haiku 5.5（校验规则、100K 分档计费、Responses 转换）；#92 Bedrock Opus/Haiku 5.5 + Sonnet 5.5 改按区域走 Geo（`claude55BedrockGeoPrefix`，无 apac，Sonnet 无 jp，其余回落 global）；#93 Kiro/Antigravity Opus/Sonnet 5.5（**未经真实账号验证**，用户要求直接合并）；#94 Bedrock Fable 5/5.1 改走 `us.`/`global.`（`fableBedrockGeoPrefix`；AWS 区域表与示例代码矛盾，**未实测**）。1 个 migration：上游 `242_drop_platform_check_constraints.sql`（`DROP CONSTRAINT IF EXISTS`，平台 CHECK 约束自此删除，kiro 事故形状不再可能）。 |
| v0.3.9 | 2026-10-07 | v0.2.11 → v0.2.14 | 47 | #86, #88（同步）；#81, #82, #83, #84, #87（依赖/审计）；#85（SEO）；#80（文档） | `06329d3cf` | #86 23 处冲突，主体是上游新平台 `typesafe` 与 fork `kiro` 落在同一批平台列表（domain 常量、ent 枚举、`binding:"oneof"`、`schedulerSnapshotPlatforms`、前端类型/选项/颜色等），全部两者并存；`router.go` 保留 fork `h.Admin.Invoice` 并加上游 `redisClient`；**`241_add_typesafe_platform.sql` 白名单补回 `kiro`**（上游重建平台 CHECK 时没有 kiro，同 v0.3.1/v0.3.4 事故形状，`TestPlatformCheckMigrationsKeepKiro` 拦截）；上游新测试补传 fork `InvoiceHandler`；两个 spec 的平台数 +1。#88 4 处：`VERSION`；`package.json`/`pnpm-lock.yaml`（上游 vue 3.5.43 + source-map-js override 与 #87 相同，取 ours 保留 vendored `xlsx@file:`）；`audit-exceptions.yml`（**不取**上游的 xlsx 0.18.5 例外）；另补上游漏改的 `UseKeyModal.spec.ts` 断言。fork：#84 xlsx 换 vendored SheetJS 0.20.3 + `deploy/Dockerfile` 内存 1536→4096；#81 axios 1.20.0；#87 vue 3.5.43；#82 审计出错判失败；#85 SEO/GEO 加固。2 个 migration：`241_add_payment_order_bonus_amount.sql`、`241_add_typesafe_platform.sql`。 |
| v0.3.8 | 2026-09-30 | v0.2.9 → v0.2.11 | 56 | #76, #77（同步）；#78, #79（发票） | `76e3590ae` | #76 5 处冲突：`VERSION`（取 ours）；`wire_gen.go`（保留 fork 的 kiro/invoice 参数 + 上游 `claudeResetCreditService`、`compositeRouteResolver`）；`gateway_request.go`（保留 fork `thinking.type` 归一化与 budget 推导 effort，加上游 `between_tools` + Sonnet 5.5 判定）；`gateway_tool_rewrite.go`（import 两边都要）；`useModelWhitelist.spec.ts`（两边用例都留）。#77 2 处：`VERSION`；`wire_gen.go`（上游把 `idempotencyCoordinator` 上移给新的 `ProvideClaudeResetCreditService` 用，保留 fork 的 `ProvideAdminHandlers` 调用）。上游 v0.2.11 的余额在途预占已确认覆盖 kiro 三条转发路径。fork：#78 修发票并发重复提交（订单行 `FOR UPDATE`）、异步退款不联动发票、退款后开票金额 / 专票费不重算；#79 新增管理后台发票对账。无 migration。 |
| v0.3.7 | 2026-09-28 | v0.2.8 → v0.2.9 | 37 | #75 | `24c3bcba6` | 1 处冲突：`VERSION`（我们 0.3.6 > 上游 0.2.9，取 ours）。纯上游同步，无 migration。 |
| v0.3.6 | 2026-09-24 | v0.2.7 → v0.2.8 | 142 | #72, #73, #74 | `308c8c598` | #72 3 处：`release.yml`（上游重写发版流程 + fork 固定 docker action v4，两边保留）、`wire_gen.go`（上游 `ProvidePluginManager` + fork kiro 构造块）、WS 抢占测试（取上游方案）；另有 2 处 git 不报、只有测试抓得到的语义分歧（保留 fork 的 `ForceAttemptHTTP2`；审核网络故障冻结判据收紧）。#73 零冲突，但上游穷举的平台配额清单漏了 fork 的 `kiro`，手工补回。#74 4 处：`VERSION`、`wire_gen.go`、`gateway_request.go`（fork 归一化 + 上游 Opus 5.5 默认 thinking）、`service/wire.go`（两个 import 都留）。带进 3 个上游 migration（`238b`/`239`/`240` 同号不同名，均不动平台 CHECK 约束）。 |
| v0.3.5 | 2026-09-19 | v0.2.5 → v0.2.7 | 71 | #68, #71（同步）；#65, #66, #67, #69, #70 | `24201e6cf` | #68 1 处：`ChannelMonitorView.grok.spec.ts`（上游硬编码 provider 数 10，取 fork 的动态 `PROVIDERS.length`，含 kiro 共 11）；grpc CVE bump 与上游同一版本，`go.mod` 自然收敛。#71 2 处：`VERSION`；`wire_gen.go`（收上游 plugin KV/账号目录，保留 fork kiro 构造块）。fork：#65 修 9 条从注册起就失效的迁移 checksum 兼容规则（算法应对 `TrimSpace` 后内容取 sha256）。无 migration。 |
| v0.3.4 | 2026-09-15 | v0.2.4 → v0.2.5 | 56 | #63, #64(hotfix) | `90e54978c`（重发） | 2 处冲突：`VERSION`（我们 0.3.3 > 上游 0.2.5，取 ours）；`wire_gen.go`（上游把 `ollamaCloudUsageService :=` 上移到 L122 给 `ProvideRateLimitService` 用，保留我们带 `kiroOAuthHandler`+`adminInvoiceHandler` 的 `ProvideAdminHandlers` 调用、删旧位置重复定义）。另修上游新增的 exhaustive `Record<GroupPlatform, KeyGroupProvider>` 缺 fork 的 `kiro` 导致的 TS2741（git 不报冲突，只有 typecheck 抓得到）。**⚠️ 首发版本上线即 crash-loop，tag/release/镜像已撤回重发** —— 见下方事故记录。 |
| v0.1.155 | 2026-07-14 | v0.1.153 → v0.1.155 | 68 | #29 | `e2b5bff8` | 1 处 add/add 去重：`http_upstream_http2_keepalive_test.go`（fork PR #28 的 HTTP/2 keepalive 补丁被上游 cherry-pick #4207 回流，取 ours 复用已有 `timeoutTestPoolSettings()` helper）。`upstream-pr/http2-keepalive` 分支本地+远端已删。 |

**⚠️ v0.3.4 事故记录（首发版本已撤回重发）**：上游 `238_opencode_go_platform.sql` 用**无幂等守卫的裸 DROP+ADD** 重建 `user_platform_quotas.platform` 与 `composite_model_routes.target_platform`，白名单取自上游平台列表，丢掉了 fork 的 `kiro`（234 加入、237 修复时保留）→ 生产库 5 行 `platform='kiro'` 违约 → `ADD CONSTRAINT` 失败 → 迁移中止 → 启动 crash-loop。**与 v0.3.1 的 237 事故完全同型，隔一个上游版本重演**。

- **漏检点**：同步时只 diff 了本次同步窗口（`BASE..upstream/main`，确实 0 个新 migration），没 diff 整个发版区间 `v0.3.3..v0.3.4` —— 238 是上一次合并（上游 0.2.4 期间）带进来的，卡在两次同步的缝里。**以后发版前必须跑 `git diff --name-status <上一个 tag> HEAD -- backend/migrations/`**。
- **修复两处并存**（覆盖互不相交的两类部署）：改 238 补回 kiro（救 crash-loop 的库——失败迁移在事务里回滚、未记账，重启会重跑修复后的内容）；新增 `240_restore_kiro_platform_constraints.sql` 兜底（救表里当时没有 kiro 行、把 kiro-less 238 **成功**应用并记账的库，那类库 238 永不重跑）。240 带幂等守卫，且排在 `238_purge_unlimited_user_platform_quotas.sql` 之后（占位行已清空，ADD CONSTRAINT 不会因存量数据失败）。
- **顺带修掉**：v0.3.1 给 237 注册的 checksum 兼容规则填的两个值与真实文件对不上，三个版本里一直失效。新守卫 `TestMigrationChecksumCompatibilityRulesMatchRealFiles` 又抓出另外 9 条同样失效的规则（均在 `v0.3.3..v0.3.4` 未变、与本次事故无关，列入 `knownStaleChecksumRules` 记账）。
- **守卫必须反向验证**：`TestPlatformCheckMigrationsKeepKiro` 的第一版断言整个文件文本含 `'kiro'`，在 kiro 被抠掉后**照样通过**——因为 238 的注释里就写着 `platform='kiro'`。改为解析 `ADD CONSTRAINT ... CHECK (...)` **子句内部的白名单**后才真正生效。
- **撤回重发流程**：`gh release delete v0.3.4 --yes --cleanup-tag`（连远程 tag 一起删）→ 删本地 tag → `git tag -f -a v0.3.4 main` → `git push --force` → 重发后 GHCR 的 `0.3.4/0.3/0/latest` 四个标签自动移到新镜像、旧的变 untagged 孤儿 → 逐个复查 `tags==[]` 后按 id 删除。⚠️ **删 GHCR 镜像需要 `read:packages,delete:packages` scope**（默认 token 没有，`gh auth refresh -s` 是交互式的，得用户自己跑）。⚠️ **tag 名复用时，已拉过旧镜像的机器必须强制 `docker pull`**，否则用的还是本地缓存的坏镜像。

**⚠️ v0.3.12 事故记录（首发版本已撤回重发）**：上游 0.2.17（`1b92038ea`）起，易支付回调验签通过后必须再调 `api.php?act=order` 查单确认才入账，失败回 502 `confirm failed`。生产用的支付FM（zhifux.com）只兼容易支付的下单和回调，**没有 `act=order`**；它的原生查单 `/queryOutOrder` 签名和返回都不同，要申请权限、费率下调 10 点、限频 3 秒（docs.zhifux.com/read/zhifufm/querybyoutno）。首发版本在支付FM 上每笔回调都确认失败、无法自动到账（上游 #8171）；支付FM 向商户群发了提醒。生产当时仍在 v0.3.11，未受影响。

- **修复（#104）**：易支付实例新增配置 `notifyConfirm`（`query` 默认 / `off` 跳过查单），逻辑在 `payment/provider/easypay_fork.go`，`easypay.go` 只在 `ConfirmNotification` 加一个条件；回调白名单加支付FM 签约类型的 `channel_order_no`；后台实例对话框加「回调查单确认」下拉。回调每次实时读实例配置（`GetInstanceConfig` 无缓存），改完立即生效，包括改之前创建的订单；`mergeConfig` 合并新字段且旧版本忽略它，所以可以**升级前**用 `PUT /api/v1/admin/payment/providers/:id` 只传 `{"config":{"notifyConfirm":"off"}}` 提前写入，做到零中断。已过期订单只有在过期后 5 分钟（`paymentGraceMinutes`）内到的回调才入账，超出只记 `PAYMENT_AFTER_EXPIRY`。
- **顺带确认的安全问题**：在 v0.3.11 上实测复现了上游 #8075 的伪造回调——建订单 A 不付款，建同金额订单 B（popup 模式，签名在浏览器可见的 submit.php 链接里）并让 `return_url` 的 userinfo 携带 `&out_trade_no=A&pid=P&trade_status=TRADE_SUCCESS&type=a`，把 B 的下单字段重新切到 `name` / `type`，得到签名有效的「A 已支付」回调，v0.3.11 接受并入账。0.2.17 的两项加固都能拦住且与 `notifyConfirm` 无关：`CanonicalizeReturnURL` 拒绝 userinfo；回调除 `name` 外取值不得含 `&` / `=`（`type` 必须吞下服务端追加的查询串）。回归测试 `easypay_notify_splice_fork_test.go`。qrcode（mapi）模式签名不外露、签名原文以 `clientip=` 开头，不受影响。关闭查单确认后剩余风险是商户密钥泄露，建议在反代上把 `/api/v1/payment/webhook/easypay` 限制为支付FM 回调出口 IP（`47.94.194.102–112`、`43.143.170.189–199`、`39.107.193.170–180`）。
- **漏检点**：同步时只核对了上游测试用的「彩虹易支付」返回格式，没有对照生产实际使用的支付平台文档。**以后同步若改到支付链路，要先对照 docs.zhifux.com 的兼容接口（`api-epay` / `v2order` / `notifyv2`）确认。**
- **撤回重发流程**：`gh release delete v0.3.12 --yes --cleanup-tag` → `git tag -f -a v0.3.12 main` → `git push origin v0.3.12 --force` → 校验 `git ls-remote origin 'refs/tags/v0.3.12^{}'` 等于 main → `release.yml` 重建 → `gh release edit` 覆盖正文 → GHCR 的 `0.3.12/0.3/0/latest` 自动移到新镜像，首发留下的 7 个旧版本按 id 删除（token 已有 `delete:packages`）。已拉过首发镜像的机器必须强制 `docker pull`。
- **重发校验**：#104 PR CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿，main `04ffa9628` 的 backend / frontend 树与 CI 验证过的 PR head `c9c54ecd2` 一致；本地 `go test ./...` / `go test -tags=unit ./...`（新增用例另跑 `-race`）/ `vue-tsc -b` / eslint / 全量 vitest（379 文件 3044 tests，仅 `xlsxExport.spec` 1 例为本地 node_modules 残留 xlsx 0.18.5 的已知问题）。重发的 `release.yml`（run 39096404971）9 个 job 一次通过；GHCR `0.3.12` 新 digest `sha256:6a8cef39…`（首发 `sha256:2ed37c41…`），`linux/amd64`+`linux/arm64` ✓，`latest` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.12 (commit: 04ffa9628…)`，二进制含 `notifyConfirm` / `channel_order_no` 与前端「回调查单确认」。首发的 7 个 GHCR 版本确认无标签后已删除。本地 golangci-lint v2.14 在 3 个上游 `openai_ws_*_test.go` 报 errcheck，main 上同样存在，CI 固定的 v2.13 不报。

**v0.3.19 校验记录**：发版前跑了 `git diff --name-status v0.3.18 HEAD -- backend/migrations/`（只有 252，CHECK 约束在新列上，不碰平台约束）；发版区间没有改动支付和发票代码，也没有删除文件。main `6ffee132a` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿，`shell` 8 秒跑完。本地验证随各 PR 做（细节见 #135 / #136 的描述和评论）：`go build ./...`、默认 / unit / integration / e2e 四种 tag 的 `go vet`、`go test ./...`（55 包）、`go test -tags=unit ./...`（61 包）、`go generate ./ent` 与 `./cmd/server` 无差异、golangci-lint（本地 v2.15，只有一直存在的 3 个 errcheck，CI 的 v2.14 不报）；新增的 `TestChannelUltrafastPricing*` 两个集成测试在本地 testcontainers Postgres 上跑过（fork 全部 migration 加 252），全量集成测试交给 CI；前端 `vue-tsc --noEmit`、eslint、`check:i18n`、全量 vitest（395 文件 3326 用例）。这次没有偶发失败。`release.yml`（run 44240255443）9 个 job 一次通过（约 7 分 45 秒）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.19` digest `sha256:9f8f30fb…`，`linux/amd64`+`linux/arm64` ✓，`latest` / `0.3` / `0` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.19 (commit: 6ffee132a…)`，把二进制 `docker cp` 出来确认含 `go1.27.4`、迁移 252、`gpt-6.2-sol` / `gpt-6.2-astra` 与 `handler.gateway.kiro_count_tokens`。发版时生产站是 0.3.18。**遗留**：运行镜像仍是 alpine 3.21.10（3.21 已于 2026-11-01 结束支持），三个 Dockerfile 与 `Dockerfile.goreleaser` 升到 3.22 及以上待单独处理。

**v0.3.18 校验记录**：发版前跑了 `git diff --name-status v0.3.17 HEAD -- backend/migrations/`（两个 251，均不碰平台约束）；发版区间的支付代码只有上游 `43511b40e` 的支付宝退款请求号（`alipay.go`），易支付链路与发票代码未动；没有删除文件。main `0ef0a5be4` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。**GitHub Pull Requests 服务降级时 PR 不触发 CI**：#131 开 PR 时状态页报 Pull Requests degraded performance，`mergeable` 一直是 `null`，`pull_request` 事件的 CI 没有启动；用 `gh workflow run backend-ci.yml --ref <分支>`（以及 `security-scan.yml`）在同一提交上手动跑通，服务恢复后 `pull_request` 那一组随后补跑也通过。本地验证随各 PR 做（细节见 #130 / #131 / #132 / #133 的描述）：`go build ./...`、默认 / unit / integration / e2e 四种 tag 的 `go vet`、`go test ./...`（55 包）、`go test -tags=unit ./...`（61 包）、`go test -tags=integration ./...`（55 包）、`go generate ./ent` 与 `./cmd/server` 无差异、`vue-tsc`、eslint、全量 vitest（394 文件 3322 用例）。偶发失败两次，均与改动无关：`TestFilterThinkingBlocksSignedHistorySkipsDecode`（`AllocsPerRun`，与另一套测试并行时失败，同 #121 一类）、`TestOpenAIWSPassthroughFirstTokenFollowsTTFTMode`（计时），单独重跑和整包重跑都通过。`release.yml`（run 44032701149）9 个 job 一次通过（约 6 分半）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.18` digest `sha256:6c25d465…`，`linux/amd64`+`linux/arm64` ✓，`latest` / `0.3` / `0` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.18 (commit: 0ef0a5be4…)`，二进制含 `go1.27.4` 和两个 251 迁移。**遗留**：运行镜像仍是 alpine 3.21.10（3.21 已于 2026-11-01 结束支持），三个 Dockerfile 与 `Dockerfile.goreleaser` 升到 3.22 及以上待单独处理。

**v0.3.17 校验记录**：发版前跑了 `git diff --name-status v0.3.16 HEAD -- backend/migrations/`（249 建索引、250 加列，均不碰平台约束）；发版区间的支付代码只有上游 #8566 的 EasyPay 退款成功码（`easypay.go` / `payment_config_service.go`，默认值不变），#125 合并时已对照支付FM 兼容接口文档确认没有退款接口，现有链路不受影响；发票代码未动。#127 删了 `frontend/public/gw-link-logo.png`，发版前请求生产站的 `/api/v1/settings/public` 和首页 HTML，确认没有引用这个路径（站点 Logo 是 data URI）。main `a6ac907b0` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。**当天 ubuntu 托管 runner 也排不到**：#127 的合并提交 `3d3ed0d18` 在 main 上的 `shell` 和 `test` 排队约 16 分钟后被取消（注解同样是 `The job was not acquired by Runner of type hosted even after multiple attempts`，0 步骤），状态页没有公告，`gh run rerun <run-id> --failed` 重跑后通过。**落后 main 的旧分支，push 事件跑的是分支自己的旧 workflow 和旧代码**：#123 的分支落后 main 101 个提交，追加提交后 push 事件仍被触发（分支上的 workflow 还没有 `branches: [main]` 过滤），用 Go 1.27.3 跑 govulncheck，报 GO-2026-6859 失败；`pull_request` 事件跑的是合并结果，通过。这类 PR 能不能合并，看 `pull_request` 那一组。#128 合并后用 `gh workflow run security-scan.yml --ref main` 验证了手动触发可用。本地验证随各 PR 做（细节见 #125 / #126 / #127 的描述）：`go build ./...`、`go build -tags embed`、默认 / unit / integration / e2e 四种 tag 的 `go vet`、`go test ./...`（55 包）、`go test -tags=unit ./...`（61 包）、`go test -tags=integration ./...`（55 包）、golangci-lint（本地 v2.15，`--new-from-rev=main`，0 issues）、`make generate` 无差异、`docker build -f deploy/Dockerfile .`、`vue-tsc`、eslint、全量 vitest（392 文件 3289 用例）。`release.yml`（run 43116307197）9 个 job 一次通过（`prepare` 排队约 4 分半）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.17` digest `sha256:e3182be7…`，`linux/amd64`+`linux/arm64` ✓，`latest` / `0.3` / `0` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.17 (commit: a6ac907b0…)`，把二进制 `docker cp` 出来确认含 `go1.27.4`、迁移 249 / 250、`us.anthropic.claude-fable-5-2` / `us.anthropic.claude-mythos-5-2`，不含 `gw-link-logo.png`；运行镜像是 alpine 3.21.10。**遗留**：alpine 3.21 已于 2026-11-01 结束支持，三个 Dockerfile（含发版用的上游文件 `Dockerfile.goreleaser`）升到 3.22 及以上待单独处理。

**v0.3.16 校验记录**：发版前跑了 `git diff --name-status v0.3.15 HEAD -- backend/migrations/`（只有 `249_mcp_oauth.sql`，只建新表，不碰平台约束）；发版区间没有改动支付和发票代码，不用对照 docs.zhifux.com。**#122 的 PR CI 一次都没触发**：push、`pull_request`、关闭再重开 PR（`pull_request_target`）、追加空提交 `2b3bd2454`，都没有产生任何 workflow run；同一时间 Cursor / Claude 两个 App 的 check suite 正常创建，5 个 workflow 都是 active，Actions 已启用，仓库是 public，状态页也没有故障，API 查不出原因。#122 在没有 CI 结果的情况下，由用户决定合并（只有本地验证），空提交也随之进了 main。用户在 Actions 页面重新启用后恢复，但**重新启用不会补跑之前的 push**。CI 和 Security Scan 都没有 `workflow_dispatch`，但对任意分支的 push 都会跑，于是推了一个指向 main 同一提交的临时分支 `ci/verify-main-b5f816a` 来触发，跑完即删（#127 之后 push 只在 main 上触发，此法不再适用，改用上面「手动补跑」的 `workflow_dispatch`）。main `b5f816a5e` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。本地：`go build ./...`、`go build -tags embed`、默认 / unit / integration / e2e 四种 tag 的 `go vet`、`go test ./...`（54 包）、`go test -tags=unit ./...`（60 包）、golangci-lint（handler / server 包，本地 v2.15，0 issues）、`vue-tsc -b`、eslint、全量 vitest（392 文件 3268 用例）全过；集成测试没在本地跑。`release.yml`（run 42533906323）9 个 job 一次通过；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.16` digest `sha256:70b4173d…`，`linux/amd64`+`linux/arm64` ✓，`latest` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.16 (commit: b5f816a5e…)`，二进制含 `request_body_memory_budget_bytes`、`disable_openai_transport_error_cooldown`、`249_mcp_oauth.sql` 与 `handler.gateway.kiro_count_tokens`。**镜像里的 busybox `grep -a` 会在二进制上漏匹配**（`handler.gateway.kiro_count_tokens` 在容器里搜不到，`docker cp` 出来用本机 grep 能搜到），校验二进制内容要拷出来再查。

**v0.3.15 校验记录**：发版前跑了 `git diff --name-status v0.3.14 HEAD -- backend/migrations/`（247、248，均不改平台约束，`TestPlatformCheckMigrationsKeepKiro` 通过）；发版区间内支付相关只有 `routes/payment.go` 给 `/admin/payment` 加全局限流，回调与易支付链路未动，无需对照 docs.zhifux.com。main `a69f2f6de` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。`shell` job（`runs-on: macos-15`）当晚约 22:00 起一度分不到 GitHub 托管 macOS runner：同一时间 ubuntu job 2～3 秒起跑，账号下无其他占用并发的任务，状态页无公告；#116 合并时 PR CI 的 `shell` 一直排队，合并删分支后被 GitHub 取消，main 上随后跑通。本地补跑 `go build -tags embed` / 默认、unit、integration、e2e 四种 tag 的 `go vet` / `go test ./...` / `go test -tags=unit ./...` 全过；集成测试和 golangci-lint 没在本地跑（CI 已在同一提交跑过）。前端：#116 受影响的 3 个 spec（40 个用例）、`vue-tsc --noEmit`、`check:i18n` 通过——本地 pnpm 12 不再读 `package.json` 的 `pnpm` 字段，`pnpm exec` 直接报 `ERR_PNPM_VERIFY_DEPS_BEFORE_RUN`，改用与 CI 一致的 `npx pnpm@9`。`release.yml`（run 40712766758）9 个 job 一次通过；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.15` digest `sha256:07a669a9…`，`linux/amd64`+`linux/arm64` ✓，`latest` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.15 (commit: a69f2f6de…)`，二进制含 `max_same_account_retries_gemini`、`max_rate_limited_account_switches` 与迁移 247 / 248。

**v0.3.14 校验记录**：发版前跑了 `git diff --name-status v0.3.13 HEAD -- backend/migrations/`（无新 migration）。main `6261e1617` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿；#111 合并时 PR CI 还没跑完，合并提交 `9cb71c4d4` 上的 CI 与 Security Scan 随后全绿。本地补跑 `go build -tags embed` / 默认、unit、integration、e2e 四种 tag 的 `go vet` / `go test ./...` / `go test -tags=unit ./...` 全过，唯一失败的仍是已知偶发的 `TestInflightEstimate_AccountMappingNoDBAndBoundedMemory`（单独跑 5/5 通过）；集成测试没在本地重跑（CI 已在同一提交跑过）。用临时测试确认环境变量 `GATEWAY_UPSTREAM_WAIT_PING_INTERVAL` 能覆盖默认值（不设 15、`0` 关闭、`30` 生效、`3` 启动校验报错）。`release.yml`（run 40083601084）9 个 job 一次通过；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.14` digest `sha256:16a4b98d…`，`linux/amd64`+`linux/arm64` ✓，`latest` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.14 (commit: 6261e1617…)`，二进制含 `upstream_wait_ping_interval` 与 `event: ping`。

**v0.3.13 校验记录**：发版前跑了 `git diff --name-status v0.3.12 HEAD -- backend/migrations/`（仅 246 + 其测试）。main `8a73263f1` 的 CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。本地补跑 `go build -tags embed` / integration、e2e tag `go vet` / `go test ./...` / `go test -tags=unit ./...` / `go test -tags=integration ./...`（52 包）全过；前端 `vue-tsc -b` / eslint / 全量 vitest（379 文件 3048 tests）全过，`xlsxExport.spec` 这次也过了（用 pnpm 9 重装后 node_modules 里是 vendored xlsx 0.20.3）。`golangci-lint` 本地 v2.15 报 3 个 errcheck（上游 `openai_ws_v2_passthrough_lifecycle_test.go`），CI 固定的 v2.13 不报。PR CI 的偶发失败都与代码无关，重跑即过：`shell` 跑在 macos-15 上排不到 runner，0 步骤被取消；`test` 的集成测试拉 `postgres:18.1-alpine3.23` 报 `No such image`。#109 合并时 PR CI 还没跑完，PR 上的 `frontend-security` 因分支基于旧 main（dompurify 3.4.14）失败；合并后 main 已是 3.4.17，main 上的 Security Scan 通过。`release.yml`（run 39982863392）9 个 job 一次通过；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.13` digest `sha256:c7441104…`，`linux/amd64`+`linux/arm64` ✓，`latest` 同 digest；拉取 arm64 镜像确认 `Sub2API 0.3.13 (commit: 8a73263f1…)`。**本地 pnpm 12 的坑**：本地 pnpm 12.15 已不再读 `package.json` 的 `pnpm` 字段（CI 用 pnpm 9），本地 `pnpm install --frozen-lockfile` 报 `ERR_PNPM_LOCKFILE_CONFIG_MISMATCH`，`pnpm exec` 报 `ERR_PNPM_VERIFY_DEPS_BEFORE_RUN`。与 CI 一致的做法是 `CI=true pnpm dlx pnpm@9.15.9 install --frozen-lockfile`，前端工具直接调 `node_modules/.bin/*`。注意 pnpm 9 在本地遇到 pnpm 12 装的 node_modules 会整个重建，加 `--lockfile-only` 也一样。

**v0.3.12 校验记录**：发版前跑了 `git diff --name-status v0.3.11 HEAD -- backend/migrations/`（无新 migration）。#102 PR CI（test 含 unit + integration / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿，merge commit `bb6e8eee6` 的树与 CI 验证过的 PR head `f9a90258e` 完全一致。本地补跑 `go build -tags embed` / 默认、unit、integration、e2e 四种 tag 编译 / `go test ./...` / `go test -tags=unit ./...` / `go test -tags=integration ./...`（52 包）/ `golangci-lint`（0 issues）/ `vue-tsc -b` / eslint / 全量 vitest（378 文件 3040 tests，仅 `xlsxExport.spec` 1 例因本地 node_modules 残留 xlsx 0.18.5 失败）。`release.yml` 一次通过（9 个 job 全绿）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.12` 多架构 `linux/amd64`+`linux/arm64` ✓，`latest` 同 digest。

**v0.3.11 校验记录**：发版前跑了 `git diff --name-status v0.3.10 HEAD -- backend/migrations/`（4 个新 migration：242_group_i18n、243–245）。新的 `242_group_i18n.sql` 和 v0.3.10 已执行的 `242_drop_platform_check_constraints.sql` 同号不同名，`schema_migrations` 按文件名记录，互不影响。main `77710ce72` 的 CI（test / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿。本地补跑 `go build -tags embed` / `go vet`（含 unit、integration tag）/ `go test ./...` / `go test -tags=unit ./...` / `go test -tags=integration ./...` / `golangci-lint`（0 issues）。全量 unit 第一次跑时 `TestInflightEstimate_AccountMappingNoDBAndBoundedMemory` 失败一次：这个上游测试用整个进程的 `HeapAlloc` 断言增长 < 8MB，全量跑时会被同一测试二进制里其他测试的分配干扰；单独跑 5/5 通过，重跑整个 `internal/service` unit 包也通过，判定为偶发。前端没在本地重跑（#99、#100 不涉及前端，#98 已跑过全量 vitest）。`release.yml` 一次通过（9 个 job 全绿）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.11` 多架构 `linux/amd64`+`linux/arm64` ✓，`latest` 同 digest。

**v0.3.10 校验记录**：发版前跑了 `git diff --name-status v0.3.9 HEAD -- backend/migrations/`（仅 242 + 其测试）；main `f713c5dca` 的 CI（test / golangci-lint / frontend / shell / release-helpers）与 Security Scan 全绿；#93 合并前在本地把它合到已含 #94 的 main 上复核（无冲突、build 与相关测试通过）。本地补跑 `go build -tags embed` / `go vet`（含 unit、integration tag）/ `go test -tags=unit ./...` / `go test ./...` / `go test -tags=integration ./...` / `golangci-lint`（0 issues）/ `vue-tsc --noEmit` / eslint `--max-warnings 0` / 全量 vitest（368 文件 2963 tests，仅 `xlsxExport.spec` 1 例因本地 node_modules 残留 xlsx 0.18.5 失败）。`release.yml` 一次通过（9 个 job 全绿）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.10` 多架构 `linux/amd64`+`linux/arm64` ✓，`latest` 同 digest。注意：本地 shell 是 zsh，`${PIPESTATUS[0]}` 为空，判定测试结果要用 `$pipestatus[1]` 或直接看 FAIL 行。

**v0.3.9 校验记录**：发版前跑了 `git diff --name-status v0.3.8 HEAD -- backend/migrations/`（2 个 241），`TestPlatformCheckMigrationsKeepKiro` / `TestTypeSafePlatformMigration` / checksum 兼容规则守卫全过；main 树与 #88 PR head 一致，CI（unit + integration + golangci-lint + frontend + security）已在该树上全绿；本地补跑 CI 不覆盖的全量 vitest（343 文件 2756 tests，仅 `xlsxExport.spec` 1 例因本地 node_modules 残留 xlsx 0.18.5 失败，lockfile 正确）与 `go build -tags embed`。`release.yml` 一次通过（9 个 job 全绿）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.9` 多架构 `linux/amd64`+`linux/arm64` ✓，`latest` 同 digest。

**v0.3.8 校验记录**：本地 `go build -tags embed` / `go vet`（含 unit、integration tag）/ `go test -tags=unit`（58 包）/ `go test ./...` / `go test -tags=integration ./...`（52 包）/ `golangci-lint`（0 issues）/ vue-tsc / eslint `--max-warnings 0` / 全量 vitest（340 文件 2726 tests）全绿；#76–#79 各自 PR CI 14 pass / 2 skipping。发票修复在真实 Postgres 上复现过重复申请（去掉 `FOR UPDATE` 后 5 次并发中至少 3 次出现两张申请），加锁后 60 次全过。`release.yml` 首次运行 `build-binaries (linux, amd64)` 因 `proxy.golang.org` 下载模块时 `stream error ... INTERNAL_ERROR` 失败（网络抖动，与代码无关），`gh run rerun <run-id> --failed` 重跑后 9 个 job 全绿（`release` / `sync-version-file` 随之重跑）；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.8` 多架构 `linux/amd64`+`linux/arm64` ✓。

**v0.3.4 校验记录**：本地 `go build -tags embed` / `go test -tags=unit`（57 包 ok，0 FAIL）/ `go test ./...` / `golangci-lint`（0 issues）/ vue-tsc / eslint `--max-warnings 0` / `pnpm build` / **全量 vitest（289 文件 2323 tests，0 FAIL）** 全绿；双向语义防丢失：正向上游 106 文件 0 丢失、反向 11 文件 0 丢失；PR CI 12 pass / 2 skipping，main CI 6/6 success；`release.yml` 4 job 全绿；GHCR `ghcr.io/hongheshan-svg/sub2api:0.3.4` 多架构 `linux/amd64`+`linux/arm64` ✓。

**v0.1.155 校验记录**：本地 `go build -tags embed` / `go test -tags=unit`（0 FAIL）/ vue-tsc / eslint / critical vitest（6 文件 91 tests）全绿；CI 真跑（test 6m23s、golangci-lint 2m40s、frontend 1m21s）；`release.yml` 4 job 全绿；GHCR `ghcr.io/hongheshan-svg/sub2api:0.1.155` 多架构 `linux/amd64`+`linux/arm64` ✓。

## 四、常见坑点 & 解决方案

### 坑 1：pnpm-lock.yaml 必须同步提交

**问题**：`package.json` 新增依赖后，CI 的 `pnpm install --frozen-lockfile` 失败。

**原因**：上游 CI 使用 pnpm，lock 文件不同步会报错。

**解决**：
```bash
cd frontend
pnpm install  # 更新 pnpm-lock.yaml
git add pnpm-lock.yaml
git commit -m "chore: update pnpm-lock.yaml"
```

---

### 坑 2：npm 和 pnpm 的 node_modules 冲突

**问题**：之前用 npm 装过 `node_modules`，pnpm install 报 `EPERM` 错误。

**解决**：
```bash
cd frontend
rm -rf node_modules  # 或 PowerShell: Remove-Item -Recurse -Force node_modules
pnpm install
```

---

### 坑 3：PowerShell 中 bcrypt hash 的 `$` 被转义

**问题**：bcrypt hash 格式如 `$2a$10$xxx...`，PowerShell 把 `$2a` 当变量解析，导致数据丢失。

**解决**：将 SQL 写入文件，用 `psql -f` 执行：
```bash
# 错误示范（PowerShell 会吃掉 $）
psql -c "INSERT INTO users ... VALUES ('$2a$10$...')"

# 正确做法
echo "INSERT INTO users ... VALUES ('\$2a\$10\$...')" > temp.sql
psql -U sub2api -h 127.0.0.1 -d sub2api -f temp.sql
```

---

### 坑 4：psql 不支持中文路径

**问题**：`psql -f "D:\中文路径\file.sql"` 报错找不到文件。

**解决**：复制到纯英文路径再执行：
```bash
cp "D:\中文路径\file.sql" "C:\temp.sql"
psql -f "C:\temp.sql"
```

---

### 坑 5：PostgreSQL 密码重置流程

**场景**：忘记 PostgreSQL 密码。

**步骤**：
1. 修改 `C:\Program Files\PostgreSQL\16\data\pg_hba.conf`
   ```
   # 将 scram-sha-256 改为 trust
   host    all    all    127.0.0.1/32    trust
   ```
2. 重启 PostgreSQL 服务
   ```powershell
   Restart-Service postgresql-x64-16
   ```
3. 无密码登录并重置
   ```bash
   psql -U postgres -h 127.0.0.1
   ALTER USER sub2api WITH PASSWORD 'sub2api';
   ALTER USER postgres WITH PASSWORD 'postgres';
   ```
4. 改回 `scram-sha-256` 并重启

---

### 坑 6：Go interface 新增方法后 test stub 必须补全

**问题**：给 interface 新增方法后，编译报错 `does not implement interface (missing method XXX)`。

**原因**：所有测试文件中实现该 interface 的 stub/mock 都必须补上新方法。

**解决**：
```bash
# 搜索所有实现该 interface 的 struct
cd backend
grep -r "type.*Stub.*struct" internal/
grep -r "type.*Mock.*struct" internal/

# 逐一补全新方法
```

---

### 坑 7：Windows 上 psql 连 localhost 的 IPv6 问题

**问题**：psql 连 `localhost` 先尝试 IPv6 (::1)，可能报错后再回退 IPv4。

**建议**：直接用 `127.0.0.1` 代替 `localhost`。

---

### 坑 8：Windows 没有 make 命令

**问题**：CI 里用 `make test-unit`，本地 Windows 没有 make。

**解决**：直接用 Makefile 里的原始命令：
```bash
# 代替 make test-unit
go test -tags=unit ./...

# 代替 make test-integration
go test -tags=integration ./...
```

---

### 坑 9：Ent Schema 修改后必须重新生成

**问题**：修改 `ent/schema/*.go` 后，代码不生效。

**解决**：
```bash
cd backend
go generate ./ent  # 重新生成 ent 代码（json.RawMessage 字段会生成为同类型的 jsontext.Value，属预期）
git add ent/       # 生成的文件也要提交
```

---

### 坑 10：前端测试看似正常，但后端调用失败（模型映射被批量误改）

**典型现象**：
- 前端按钮点测看起来正常；
- 实际通过 API/客户端调用时返回 `Service temporarily unavailable` 或提示无可用账号；
- 常见于 OpenAI 账号（例如 Codex 模型）在批量修改后突然不可用。

**根因**：
- OpenAI 账号编辑页默认不显式展示映射规则，容易让人误以为“没映射也没关系”；
- 但在**批量修改同时选中不同平台账号**（OpenAI + Antigravity/Gemini）时，模型白名单/映射可能被跨平台策略覆盖；
- 结果是 OpenAI 账号的关键模型映射丢失或被改坏，后端选不到可用账号。

**修复方案（按优先级）**：
1. **快速修复（推荐）**：在批量修改中补回正确的透传映射（例如 `gpt-5.3-codex -> gpt-5.3-codex-spark`）。
2. **彻底重建**：删除并重新添加全部相关账号（最稳但成本高）。

**关键经验**：
- 如果某模型已被软件内置默认映射覆盖，通常不需要额外再加透传；
- 但当上游模型更新快于本仓库默认映射时，**手动批量添加透传映射**是最简单、最低风险的临时兜底方案；
- 批量操作前尽量按平台分组，不要混选不同平台账号。

---

### 坑 11：PR 提交前检查清单

提交 PR 前务必本地验证：

- [ ] `go test -tags=unit ./...` 通过
- [ ] `go test -tags=integration ./...` 通过
- [ ] `golangci-lint run ./...` 无新增问题
- [ ] `pnpm-lock.yaml` 已同步（如果改了 package.json）
- [ ] 所有 test stub 补全新接口方法（如果改了 interface）
- [ ] Ent 生成的代码已提交（如果改了 schema）

---

### 坑 12：同步上游时 VERSION 冲突 —— 保留 fork 版本，不要降级

**背景**：fork 有自己独立的版本号节奏，且**领先 upstream**。例如 2026-06 同步时 upstream 在 `0.1.136`，而我们 fork 已自己 bump 到 `0.1.138`（merge-base 为 `0.1.135`）。

**问题**：`git merge upstream/main` 时 `backend/cmd/server/VERSION` 必然冲突（两边都改过同一行）。

**解决**：**保留 HEAD（fork）的较高版本，不要选 upstream 的较低版本** —— 否则等于把 fork 的版本号降级。

```bash
# VERSION 冲突时：保留 fork 当前值，而不是 upstream 的
printf '0.1.138\n' > backend/cmd/server/VERSION
git add backend/cmd/server/VERSION
```

**同步上游时的典型冲突集**（均为 fork 附加功能 vs upstream 新增的"两边都加行"机械冲突，保留双方即可）：

- `backend/internal/handler/handler.go` / `wire.go`：保留 fork 的 handler（如 `Invoice`）**＋** upstream 新增的（如 `Compliance`）
- `backend/cmd/server/wire_gen.go`：是纯生成产物（#99 起发票的依赖都走注册的 provider），冲突时不用手工合，先解决 `wire.go` / 各层 provider set 的冲突，再重新生成：`cd backend && go generate ./cmd/server`（或 `make generate`，连 ent 一起），然后 `go build ./...` 验证。`main.go` 的 `go:generate` 指令固定了 `wire@v0.7.0`（fork；与 `go.mod` 里的 wire 版本一致，升级 wire 时一起改），不带版本号时会因 `go.sum` 缺 wire CLI 自身依赖的校验和报 `missing go.sum entry for module providing package github.com/google/subcommands`——同步上游时这一行如果冲突，保留带版本号的写法
- 前端若两边对同一处做了等价重构（如 `bedrock_cc_compat` 改顶层 bool），取 fork 版

**相关标签坑**：fork 自己的 `vX.Y.Z` release tag 可能和 upstream 的同名标签撞名（指向不同提交）。`git fetch upstream --tags` 会提示 `would clobber existing tag`，这是预期现象，**不要用 `--force` 覆盖 fork 自己的发布标签**。

## 五、常用命令速查

### 数据库操作

```bash
# 连接数据库
psql -U sub2api -h 127.0.0.1 -d sub2api

# 查看所有用户
psql -U postgres -h 127.0.0.1 -c "\du"

# 查看所有数据库
psql -U postgres -h 127.0.0.1 -c "\l"

# 执行 SQL 文件
psql -U sub2api -h 127.0.0.1 -d sub2api -f migration.sql
```

### Git 操作

```bash
# 同步上游（会有冲突，VERSION 等的处理见「坑 12」）
git fetch upstream
git checkout main
git merge upstream/main
# 解决冲突：VERSION 保留 fork 较高版本；handler/wire 保留双方；wire_gen.go 重新生成（见「坑 12」）；go build ./... 验证
# 落地走 PR（不直接 push 到共享 main）：
git switch -c chore/sync-upstream-<日期>
git push -u origin chore/sync-upstream-<日期>
gh pr create --base main

# 创建功能分支
git checkout -b feature/xxx

# Rebase 到最新 main
git fetch upstream
git rebase upstream/main
```

### 前端操作

```bash
# 安装依赖（必须用 pnpm）
cd frontend
pnpm install

# 开发服务器
pnpm dev

# 构建
pnpm build
```

### 后端操作

```bash
# 运行服务器
cd backend
go run ./cmd/server/

# 生成 Ent 代码
go generate ./ent

# 生成 Wire 代码（改了 provider set 之后）
go generate ./cmd/server

# 两个一起
make generate

# 运行测试
go test -tags=unit ./...
go test -tags=integration ./...

# Lint 检查
golangci-lint run ./...
```

## 六、项目结构速览

```
sub2api/
├── backend/
│   ├── cmd/server/          # 主程序入口
│   ├── ent/                 # Ent ORM 生成代码
│   │   └── schema/          # 数据库 Schema 定义
│   ├── internal/
│   │   ├── handler/         # HTTP 处理器
│   │   ├── service/         # 业务逻辑
│   │   ├── repository/      # 数据访问层
│   │   └── server/          # 服务器配置
│   ├── migrations/          # 数据库迁移脚本
│   └── config.yaml          # 配置文件
├── frontend/
│   ├── src/
│   │   ├── api/             # API 调用
│   │   ├── components/      # Vue 组件
│   │   ├── views/           # 页面视图
│   │   ├── types/           # TypeScript 类型
│   │   └── i18n/            # 国际化
│   ├── package.json         # 依赖配置
│   └── pnpm-lock.yaml       # pnpm 锁文件（必须提交）
├── DEV_GUIDE.md             # 本文档
├── CLAUDE.md                # Claude Code 指南（gitignored，本地文件）
└── AGENTS.md                # Codex 指南（gitignored，本地文件）
```

## 七、参考资源

- [上游仓库](https://github.com/Wei-Shaw/sub2api)
- [Ent 文档](https://entgo.io/docs/getting-started)
- [Vue3 文档](https://vuejs.org/)
- [pnpm 文档](https://pnpm.io/)
