# TokenPower for Magpie

独立的 Magpie 供应商插件（`v0.4.0`），供应商 ID 为 `tokenpower`。采用**薄客户端上下文协议 + 网关厚采集**架构，无需安装 npm 依赖，员工侧零遥测配置开关。

- **推荐 Magpie 版本**：`>= 0.1.4085`（支持 `model.also` 多协议直通）。

## 接入

1. 登录 [TokenPower → API 密钥](https://tokenpower.link/keys)，使用公司发放的模型 API 密钥。
2. 在本仓库根目录运行：

   ```sh
   magpie plugin add ./magpie-tokenpower
   magpie plugin login tokenpower
   ```

3. 选择 `tokenpower/<模型>` 即可直接发起任务。

## 薄客户端 14 个 `X-Mozia-*` 只读上下文头

插件不再负责 OTLP 上报、流式拦截、提示词提取或客户端开关，只对 POST 模型请求附加最多 14 个轻量级只读上下文头（总大小 `< 500` 字节，本地 Git 检查按目录缓存 8 秒）：

- **代码与仓库上下文（6 个）**：`X-Mozia-Repo`（仅公司组织 `MoziaVerse/<repo>`，绝不外泄私有/外部仓库名）、`X-Mozia-Repo-Scope`（`company` / `external` / `none` / `remote`）、`X-Mozia-Subdir`（相对子目录）、`X-Mozia-Branch`、`X-Mozia-Commit`（8 位短 SHA）、`X-Mozia-Worktree`（`1` / `0`）
- **会话与调用方（5 个）**：`X-Mozia-Session`（本地派生匿名会话哈希）、`X-Mozia-Agent`、`X-Mozia-Subagent`（区分主会话与子 Agent）、`X-Mozia-Caller`、`X-Mozia-Via`
- **风控与运维（3 个）**：`X-Mozia-Device`（匿名设备指纹哈希）、`X-Mozia-Plugin`（插件版本）、`X-Mozia-Client-Ts`（客户端毫秒时间戳）

TokenPower 网关在收到请求后立即剥离全部 `X-Mozia-*` 请求头（绝不透传至任何上游模型供应商），仅对在 Mozia ERP 白名单登记的公司 Key 进行异步旁路采集与脱敏入库。

## 验证

```sh
node --test magpie-tokenpower/index.test.mjs
bun test magpie-tokenpower/index.test.mjs
```
