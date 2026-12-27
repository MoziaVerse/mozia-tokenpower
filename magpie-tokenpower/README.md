# TokenPower for Magpie

独立的 Magpie 供应商插件（`v0.5.3`），供应商 ID 为 `tokenpower`。采用**薄客户端上下文协议 + 网关厚采集**架构，零第三方依赖，员工侧无需额外遥测配置。

- **推荐 Magpie 版本**：`>= 0.1.4085`（支持 `model.also` 多协议直通）。

## 安装与登录

1. 登录 [TokenPower → API 密钥](https://tokenpower.link/keys)，获取你的模型 API 密钥。
2. 在终端运行（或直接在 Magpie 客户端「插件」页搜索 `magpie-tokenpower` 安装）：

   ```sh
   magpie plugin add magpie-tokenpower
   magpie plugin login tokenpower
   ```

3. 选择 `tokenpower/<模型>` 即可直接发起任务。

## 薄客户端 15 个 `X-Mozia-*` 只读上下文头

插件不进行 OTLP 上报、流式拦截或提示词读取，只对发往 `tokenpower.link` 的 POST 模型请求附加最多 15 个轻量只读上下文头（总大小 `< 600` 字节，本地 Git 检查按目录缓存 8 秒）：

- **代码与工作区上下文（7 个）**：`X-Mozia-Repo`（按 `origin` → `upstream` → 其余本地 remote 顺序仅识别公司组织仓库，兼容 Fork 工作流，绝不上报私有/外部仓库名）、`X-Mozia-Repo-Scope`（`company` / `external` / `none` / `remote`）、`X-Mozia-Subdir`（仓内相对子目录）、`X-Mozia-Work-Dir`（非外部仓时的末级工作文件夹名，自动过滤噪声目录与绝对路径）、`X-Mozia-Branch`、`X-Mozia-Commit`（8 位短 SHA）、`X-Mozia-Worktree`（`1` / `0`）
- **会话与调用方（5 个）**：`X-Mozia-Session`（本地派生匿名会话哈希）、`X-Mozia-Agent`、`X-Mozia-Subagent`（区分主会话与子 Agent）、`X-Mozia-Caller`、`X-Mozia-Via`
- **风控与运维（3 个）**：`X-Mozia-Device`（匿名设备指纹哈希）、`X-Mozia-Plugin`（插件版本）、`X-Mozia-Client-Ts`（客户端毫秒时间戳）

TokenPower 网关在收到请求后立即剥离全部 `X-Mozia-*` 请求头（绝不透传至任何上游模型供应商），仅对在 Mozia ERP 白名单登记的公司 Key 进行异步旁路采集与脱敏入库。

## 验证

```sh
node --test index.test.mjs
bun test index.test.mjs
```
