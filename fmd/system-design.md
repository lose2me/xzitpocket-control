# 掌上徐工控制台系统设计

## 1. 定位与边界

control 是 Go + Vue CDN + Vuetify 4 + SQLite 的模块化单体，面向 xzitpocket 提供设备登记、用户会话、活跃统计、风控记录、审计、APP 发布配置、内置文库和教材/课程汇总。

OA 登录由 xzitpocket 客户端完成。control 不读取、转发或保存 OA 密码、Cookie、Ticket 或 OA 响应，只接收客户端完成登录后提交的学号、显示名、固定伪名和设备断言。

control 不可用时，不影响 OA 登录、APP 启动和免费功能；只影响 control 相关的新会话、统计上报和受保护题库读取。

## 2. 架构

```text
xzitpocket 客户端
  ├─ 直接访问 OA
  ├─ 保存 OA 登录结果
  └─ 上传学号、伪名和设备断言
          │
          ▼
control 单体
  ├─ httpapi：路由、认证、请求校验
  ├─ app：身份、会话、统计、发布配置、文库、采集、风控
  ├─ store/sqlite：事务和查询
  └─ web：嵌入式 Vue 管理后台
          │
          ▼
      SQLite（WAL）
```

新增功能沿用 `httpapi -> app -> store/sqlite` 三层，不拆分微服务，不引入 Redis 或消息队列。

## 3. 身份与会话

### 3.1 设备

客户端为每次安装生成 `installation_id` 和 P-256 密钥对，并签名：

```text
xzitpocket-control-device
installation_id
public_key
platform
app_version
created_at
```

control 校验签名和时间窗口后生成 `device_id`、`device_serial` 和随机 `device_token`。数据库只保存令牌 HMAC 和公钥，不保存私钥。

`installation_id` 是安装实例标识；卸载重装或重新生成安装标识会产生新的设备记录。`device_serial` 只用于设备识别、会话关联和风控展示，不作为文库业务身份。

### 3.2 登录

客户端先直接完成 OA 登录，再请求一次性 challenge。断言签名原文为：

```text
xzitpocket-control-login
challenge_id
challenge
device_serial
student_id
student_alias
display_name
college_name
class_name
major_name
asserted_at
```

control 验证设备签名、challenge 一次性使用、学号格式和伪名后，按学号哈希查找或创建用户，绑定当前设备并创建会话。同一学号可在多台设备登录；设备切换账号只撤销该设备在旧账号上的会话。

学院、班级、专业字段即使为空也参与签名。上传与写操作（`/courses`、`/share-codes`、`/library/cdks/redeem`、`/resource-center/submissions*`）须携带 `X-Student-ID`：缺失时返回 `426 client_update_required`（≤2.1.0 的客户端不会带该头，用这条提示升到 2.2.0），格式非法返回 `400 student_id_required`，与会话账号不一致返回 `403`。设备注册、`/auth/*`、遥测与错误上报不设这道门禁——老客户端必须仍能注册、登录、刷新令牌和上报事件，否则一次协议升级就会让整批旧版本永久失联（2026-10-28 事故即为此）。登录资格与断言的请求头须与正文一致（请求头为空时跳过比对）；刷新令牌须与会话绑定账号一致。管理员接口不使用此学号协议。

伪名固定为 `SHA-256("xzitpocket-control|student|" + student_id)` 的小写十六进制字符串，不带版本号。access token 有效期 15 分钟，refresh token 有效期 30 天，刷新时轮换；数据库只保存 HMAC。

## 4. 内置文库

### 4.1 模型

| 表 | 用途 |
| --- | --- |
| `question_banks` | 随机题库 ID、名称、状态、首个关联课程编号和 CDK 解锁开关 |
| `question_bank_courses` | 题库与多个课程编号的关联 |
| `questions` | 题号、题型、题干和答案 |
| `question_options` | 选择题选项 |
| `library_cdks` | 单题库、单次使用的 CDK |

题库可关联多个课程编号，`question_banks.course_code` 保留第一个用于排序，完整关联在 `question_bank_courses`。

题库状态只有 `active`、`disabled`。创建时 control 生成带 `QB-` 前缀的随机 ID，列表按名称排序。完整课程关联通过 `courseCodes` 数组提交，不接受旧的单课程字段。题目按题号、选项按标签保留稳定 ID，内容未变化的保存不改写数据库。

题型固定为 `单选题`、`多选题`、`判断题`、`填空题`。服务端校验题号唯一、选项标签唯一及答案引用关系。

### 4.2 JSON

用户读取 `GET /api/v1/question-banks/{id}`，成功响应为：

```json
{
  "questionBank": {
    "id": "QB-0123456789abcdef12",
    "name": "计算机基础知识测验",
    "requiresCDK": false,
    "courseCode": "3007B0001",
    "courseCodes": ["3007B0001"],
    "questions": [
      {
        "questionNumber": 1,
        "type": "单选题",
        "title": "第1题",
        "questionText": "以下哪个是计算机的核心部件？",
        "options": [
          {"label": "A", "text": "显示器"},
          {"label": "B", "text": "CPU"}
        ],
        "correctAnswer": "B"
      }
    ]
  }
}
```

多选答案为逗号分隔标签，填空题 `options` 必须为空。受保护题库要求当前学号已兑换对应 CDK，否则返回 `question_bank_locked`。

### 4.3 CDK

管理员通过 `POST /api/v1/admin/library-cdks` 生成 CDK，可用 `count` 批量生成，单次最多 500 个。CDK 明文只在创建响应中返回一次，数据库只保存哈希。首次兑换绑定学号，同一学号重复兑换幂等，其他学号拒绝；同一学号换设备仍可访问。

## 5. 课程与书单采集

客户端登录成功、拉取课表与书单后，把课程数据上报给 control：每门课程一条，按课程编号唯一；课程使用的教材单独成表，通过课程编号关联。上报异步进行，失败只记录日志，不影响客户端功能。

### 5.1 模型

| 表 | 唯一键 | 用途 |
| --- | --- | --- |
| `courses` | `code` | 每门课程一条，记录课程名 |
| `textbooks` | `(name, tags, course_code)` | 每本教材一条，`course_code` 保留首个关联课程 |
| `textbook_courses` | `(textbook_id, course_code)` | 教材与多个课程编号的关联 |

教材可关联多个课程，完整关联保存在 `textbook_courses`；`textbooks.course_code` 保留第一个用于排序和旧客户端。改动教材的名称/标签不会丢失关联，也可在后台手动改关联课程。课程页的「书籍信息」只读，由关联派生，一本教材会出现在它关联的每个课程下。

### 5.2 端点

| 方法 | 路径 | 认证 |
| --- | --- | --- |
| POST | `/api/v1/courses` | 用户会话（课程 + 教材一起上报） |
| GET/POST | `/api/v1/admin/courses` | 管理员 |
| GET/PUT/DELETE | `/api/v1/admin/courses/{id}` | 管理员 |
| GET/POST | `/api/v1/admin/textbooks` | 管理员 |
| GET/PUT/DELETE | `/api/v1/admin/textbooks/{id}` | 管理员 |

批量上报单次最多 200 条，单批内按课程编号去重；每门课程最多 50 本教材。

### 5.3 唯一性与关联

课程编号唯一，已有课程不覆盖，只补空课程名；教材按 `(name, tags, course_code)` 唯一，已有记录不覆盖。教材可关联多个课程编号，编辑教材信息不会改变关联，管理员可在书单页多选修改关联课程；删除后客户端再次上报会重新收录，不做墓碑。

### 5.4 验收标准

- 课程按 `code` 唯一，教材按 `(name, tags, course_code)` 唯一；
- 编辑教材信息不丢关联，且可多选修改关联课程；
- 上报失败不影响客户端课表；
- 管理后台可搜索、新建、编辑和删除课程与教材记录。

## 6. 活跃统计、风控与审计

允许事件：`app_start`、`foreground`、`control_login_success`、`logout`、`library_open`、`share_code`、`service_open`。`POST /api/v1/telemetry/events` 接受事件数组；同一设备的 `event_id` 幂等。DAU/WAU/MAU 使用当天及近 7/30 个日历日去重统计，原始事件默认保留 90 天。

总览提供用户、设备、事件趋势，以及文库 CDK 今日、本周和累计成功兑换数。

风控只观察并列出两类异常：短时间登录尝试过多、账号绑定设备过多。达到阈值创建 `risk_events`，后台可清空记录，并可对关联设备执行封禁或恢复；封禁设备会撤销其现有会话。重要写操作记录 `audit_logs`。

## 7. 管理 API

管理员登录：`POST /api/v1/admin/session`，请求体 `{"key":"..."}`。控制台按密钥识别管理员：`.env` 的 `CONTROL_ADMIN_KEY` 是超级管理员，其余管理员由超管在后台「管理员」页面创建或删除（按页面授权 `r`/`rw`，通配 `*=rw` 仅限超管）；`.env` 不再播种其他管理员，浏览器使用会话 Cookie 和 CSRF，脚本可使用 Bearer 管理员令牌。

| 方法 | 路径 |
| --- | --- |
| GET | `/admin/metrics/overview`、`/series`、`/breakdown` |
| GET | `/admin/users`、`/admin/users/{id}` |
| PATCH | `/admin/users/{id}/status` |
| GET | `/admin/devices`、`/admin/risk-events`、`/admin/audit` |
| PATCH | `/admin/devices/{id}/status`、`/admin/risk-events/{id}` |
| DELETE | `/admin/risk-events` |
| GET/POST | `/admin/question-banks` |
| GET/PUT/DELETE | `/admin/question-banks/{id}` |
| GET/POST | `/admin/textbooks` |
| GET/PUT/DELETE | `/admin/textbooks/{id}` |
| GET/POST | `/admin/courses` |
| GET/PUT/DELETE | `/admin/courses/{id}` |
| GET/POST | `/admin/library-cdks` |
| PATCH | `/admin/library-cdks/{id}` |
| GET | `/app/release`（公开读取 APP 发布信息） |
| GET | `/admin/app/release` |
| PUT | `/admin/app/release` |
| GET/PUT | `/admin/settings`（运行配置，保存后即时生效） |
| POST/DELETE | `/admin/session` |

题库创建和更新只接受 `{ "questionBank": ... }`；创建不带题库 ID，更新通过 URL 指定 ID。课程关联只通过 `courseCodes` 数组提交，未关联时返回空数组。错误统一返回 `error.code`、`error.message` 和 `request_id`。

## 7.1 APP 发布配置

管理后台「APP 配置」页只维护当前 APP 的最新版版本号和下载 URL。配置保存在 `app_release_config` 单例表中，更新操作写入 `audit_logs`，动作名为 `app_release_update`。客户端未来可通过无需登录的 `GET /api/v1/app/release` 读取：

```json
{
  "latestVersion": "2.0.4",
  "downloadUrl": "https://example.com/xzitpocket.apk"
}
```

版本号必须以数字开头，下载地址必须是绝对 HTTP 或 HTTPS 地址；control 不负责托管安装包文件。

## 8. 配置与数据

程序只读取运行目录 `data/.env`，不读取系统环境变量。文件缺失时自动创建并生成随机密钥。

`.env` 只保留**系统设置**：进程启动前就要用到、或与历史数据绑定的项。

| 配置项 | 默认值 | 用途 |
| --- | --- | --- |
| `CONTROL_ADDR` | `127.0.0.1:8080` | 监听地址 |
| `CONTROL_DB` | `data/control.db` | SQLite 路径 |
| `CONTROL_WEB_DIR` | 空 | 后台静态文件目录，空则用内嵌前端 |
| `CONTROL_TOKEN_PEPPER` | 自动生成 | 令牌 HMAC（与当前数据库绑定） |
| `CONTROL_ID_PEPPER` | 自动生成 | 学号/IP HMAC（与当前数据库绑定） |
| `CONTROL_ENCRYPTION_KEY` | 自动生成 | 学号与管理员密钥加密（与当前数据库绑定） |
| `CONTROL_ADMIN_KEY` | `change-me` | 超管密钥，每次启动同步到 `admin_users` |
| `CONTROL_AI_WORK_DIR` | `<db 目录>/ai-work` | AI 临时目录 |
| `CONTROL_AI_MATHJAX_DIR` | `ai-math` | MathJax 渲染目录 |

其余运行配置存在 `app_settings` 表，由后台「WEB 配置」页读写，保存后立即生效（`app.Config.UpdateSettings` → `applyRuntimeUpdates`），不需要重启：对外地址、事件/审计保留天数、概览显示比例、风控阈值、COS/CDN/监控凭证和全部 AI 参数（配置 API Key 即启用 AI，没有单独开关）。AI 的预检系统提示词、预检指令、合并解析系统提示词、解析指令也都是运行配置（`CONTROL_AI_PROMPT_*`），留空则回退到 `internal/ai/prompt.go` 的内置模板。一次解析同时生成精简版（basic）和小学生版（more）两份 PDF。扫描每 10 秒为新试卷入队，并把失败满 30 分钟的任务重新排队，额度不足或服务商故障恢复后会自动重试。

- 首次启动时用 `.env` 里的同名值（或默认值）播种 `app_settings`，之后数据库是唯一来源；再改 `.env` 不会覆盖已保存的值。
- Secret 类配置（COS/CDN/监控凭证、AI API Key）写入前用 `CONTROL_ENCRYPTION_KEY` 加密，前缀 `enc:v1:`；`GET /admin/settings` 只返回 `set: true`，不回显明文。
- 页面权限复用 `config` 页（读写分离），写操作记录 `audit_logs.settings_update`（只记 key 名）。

侧边栏把配置分成两页：「APP 配置」= APP 发布配置（正式/测试）+ 学校校历；「WEB 配置」= 运行配置（`app_settings`），页内再按「常规 / 风控 / 对象存储 / CDN / 主机监控 / AI 试卷解析」分类用 tab 切换。两页共用同一个 `config` 页面授权，`admin_users.permissions` 中使用 `config=r/rw` 授权。

表和索引定义在 `internal/store/sqlite/schema.sql`，资源版本触发器定义在 `resource_center.go`。`InitSchema` 在事务内初始化当前结构，不再迁移或重置历史数据库；两个项目按当前版本配套全新部署。SQLite 开启外键、WAL 和 `busy_timeout=5000`。

## 9. 响应式后台

管理后台使用 Vuetify 4 CDN，桌面端固定侧栏，移动端临时抽屉；表格在窄屏横向滚动，工具栏和表单自动换行。导航使用纯色背景和明确的悬停、选中状态，不使用渐变。分页、空状态和辅助标签使用中文。

## 10. 验收标准

- OA 凭据不会进入 control；
- 同一学号可在多设备登录，设备签名不阻止其他设备；
- 伪名稳定且不带版本号；
- control 故障不影响 OA 和免费功能；
- 题库 JSON 字段稳定、题型和答案关系有效；
- CDK 按学号绑定、批量生成、可搜索且明文不落库；
- 题库 ID 自动生成且不重复，顺序 ID 可调整且不重复，停用后仍显示；
- 管理员可在用户列表直接手动停用用户，停用状态会阻止其会话继续使用；
- 风控只记录展示；
- `go test ./...`、`go vet ./...`、`node --check web/app.js` 和 `git diff --check` 通过。

资源中心使用 `resource_revisions` 记录全局及各课程的单调版本，触发器随内容事务更新，跳过无变化的写入和下载计数。响应先读取版本再读取列表，避免把旧列表保存为较新的版本。封面选择首个实际有封面的教材，`cover_version` 由封面地址和该教材更新时间生成，与课程试卷增删解耦；同一封面地址被覆盖上传时，同时刷新所有共享教材。一次 AI 任务生成两份报告，数据库不再保存旧的逐模式任务字段。

教材、试卷列表及其签名下载接口返回 `file_version`，解析结果也携带对应文件版本。版本从不可变文件的存储地址生成，不新增数据库字段，修改名称、标签、封面等元信息不会改变文档版本。app 以资源 ID、格式和文件版本记录下载，以版本区分签名地址缓存；替换后显示“未下载”，保留旧下载文件。签名响应与列表版本不符时刷新列表并提示重试，避免把新文件登记为旧版本。
