# 社交业务 CRUD 接口

功能参考 [GCFeed](https://github.com/LeoninCS/GCFeed/tree/8cf995cfa03985c335594c453ea050df5c0f1b6a/apps/api/internal)，按本项目的 Gin、GORM、MySQL 和 `Repo → Service → Handler` 结构适配。

写接口的账号身份统一读取 Bearer token。传入其他 `author_id`、`account_id` 不会改变操作者。分页列表使用 `limit`（默认 20，最大 100）和 `before_id`；下一页传上次返回的 `next_id`，由 `has_more` 判断是否继续。

## 评论

| POST 路径 | 请求 JSON | 登录 | 响应 |
|---|---|---|---|
| `/comment/publish` | `{"video_id":1,"content":"一条评论"}`，回复时增加 `"reply_to_id":100` | 必须 | `comment`，状态码 201；正文和计数已提交 |
| `/comment/list` | `{"video_id":1,"limit":20,"before_id":0}` | 可不登录 | 平铺返回未删除的评论及回复，包含 `comments`、`next_id`、`has_more` |
| `/comment/listAll` | 同上 | 可不登录 | 单页评论数组，兼容原页面 |
| `/comment/listThreads` | `{"video_id":1,"limit":20,"before_id":0}` | 可不登录 | 一级评论列表，保留已删除评论占位；每条附带 `likes_count` 和 `is_liked` |
| `/comment/listReplies` | `{"root_id":100,"limit":20,"before_id":0}` | 可不登录 | 一级评论下的回复列表，保留已删除回复占位；每条附带 `likes_count` 和 `is_liked` |
| `/comment/delete` | `{"comment_id":1}` | 必须 | `changed`，表示正文实际删除成功 |
| `/comment/like` | `{"comment_id":1}` | 必须 | `is_liked`、`changed`，支持一级评论和回复 |
| `/comment/unlike` | `{"comment_id":1}` | 必须 | `is_liked`、`changed`，支持一级评论和回复 |

正文去除首尾空白后要求 1～1000 个字符。`reply_to_id` 指直接回复的评论，后端校验它属于相同视频且未删除，并从目标评论确定 `root_id`。一级评论的两个关系字段为 `null`；回复列表返回 `reply_to_username`。同一楼内按评论 ID 倒序分页。

只能删除自己的评论（越权 403）；视频或评论不存在返回 404。删除会清空正文并标记 `is_deleted`，分层接口保留占位，使其他人的回复不受影响；对已删除的目标不能再回复。发布和删除在事务中保存正文变更及更新计数；视频评论数包含未删除的一级评论和回复。视频作者收到一级评论通知，被回复人收到回复通知，自己回复自己不产生通知。删除视频会同时清理评论。

评论和回复的点赞统一保存到 `comment_likes`，联合唯一索引 `(comment_id, account_id)` 保证重复点赞幂等；两种操作均对目标评论加共享锁，与逻辑删除协调。遇到 MySQL 1213 死锁时带退避重试完整事务，最多重试 3 次。被删除评论不能点赞或取消点赞，已有点赞关系保留但占位不显示（`likes_count=0`、`is_liked=false`）；评论被物理删除时由外键级联清理。一级评论删除不影响有效回复的点赞。

分层列表先分页，再用一次聚合查询批量读取当前页的评论点赞数和个人点赞状态，不影响视频点赞数；空结果默认零和 `false`。游客的 `is_liked` 为 `false`，有效 token 会计算个人状态，携带无效 token 返回 401。旧平铺接口 `/comment/list` 和 `/comment/listAll` 保持原来的响应结构。

新增点赞会在事务内向评论作者写入通知，自己点赞自己和重复点赞不产生通知；取消后再点赞生成新通知。通知包含 `kind=comment_like`、`video_id` 和 `comment_id`，按事件键去重。取消点赞或删除评论不会撤回已有通知。

升级后 `comments` 新增关系和删除标记字段，旧评论默认作为未删除的一级评论。离线重算 `video_counters` 排除已删除评论；榜单填桶统计未删除评论，但填桶只回溯最近 3 个完整小时，已写入更早小时桶的删除不会即时重算。

## 收藏

以下接口均要求登录：

| POST 路径 | 请求 JSON | 响应 |
|---|---|---|
| `/favorite/favorite` | `{"video_id":1}` | `is_favorited`、`changed` |
| `/favorite/unfavorite` | `{"video_id":1}` | 同上 |
| `/favorite/isFavorited` | `{"video_id":1}` | `is_favorited` |
| `/favorite/listMyFavorites` | `{"limit":20,"before_id":0}` | `video_list`、`next_id`、`has_more` |

列表按收藏记录 ID 倒序，游标是收藏关系 ID，视频字段 `id` 仍为视频 ID。重复操作不改变计数；列表只属于当前登录账号。计数在收藏事务内更新，不清除视频资料缓存；删除视频同步清理收藏关系。当前列表直接查 MySQL，不把个人收藏状态写进公共缓存。

## 关注

以下接口均要求登录：

| POST 路径 | 请求 JSON | 响应 |
|---|---|---|
| `/social/follow` | `{"vlogger_id":2}` | `is_following`、操作者的 `following_count`、目标的 `follower_count` |
| `/social/unfollow` | 同上 | 同上 |
| `/social/isFollowing` | 同上 | `is_following` |
| `/social/getAllFollowers` | `{"vlogger_id":2,"limit":20,"before_id":0}` | `followers`、`next_id`、`has_more`、`total` |
| `/social/getAllVloggers` | `{"follower_id":2,"limit":20,"before_id":0}` | `vloggers`、`next_id`、`has_more`、`total` |

列表不传目标 ID 时默认当前账号。列表只包含公开账号资料；游标使用关注关系 ID，用户的 `id` 仍是账号 ID。后端提供分页，现有页面逐页读取完整关系用于关注状态与列表展示。

不允许关注/取关自己，重复操作保持幂等。写入前按账号 ID 升序锁定双方账号，避免相互关注时锁顺序反转。关注关系使用唯一索引；关注数、粉丝数从关系表查询。关注流的视频查询在后续模块接入，本轮只完成关系 CRUD。

## 互动通知

以下接口均要求登录，接收人始终从 JWT 获取：

| POST 路径 | 请求 JSON | 响应 |
|---|---|---|
| `/notification/list` | `{"limit":20,"before_id":0,"unread_only":false}` | `messages`、`next_id`、`has_more` |
| `/notification/unreadCount` | `{}` | `unread_count` |
| `/notification/markRead` | `{"message_ids":[1,2]}` 或 `{"all":true}` | `updated_count`，实际从未读变为已读的条数 |
| `/notification/delete` | `{"message_id":1}` | 删除成功提示 |

视频点赞、评论点赞、收藏、评论和关注的新增操作在同一个 MySQL 事务中写入通知；写入失败会回滚业务。视频点赞、收藏、评论的计数也在对应业务事务内更新；评论点赞数直接查询 `comment_likes`。唯一事件键由操作类型和业务记录 ID 组成；重复操作不重复发通知，取消后再次操作会生成新通知。自己的互动不通知自己。一级评论通知与回复通知使用不同提示。

通知没有对普通客户端开放“创建”接口。标记已读最多传 100 个 ID，空数组不会隐式标记全部；全量标记须显式传 `all=true`。操作其他人的 ID 不会改动其他人的通知；越权删除统一返回 404。

通知作为历史记录保留；取消点赞、取消收藏、取关、删除评论或视频时不会撤回已发出的通知，关联视频被删除后访问详情会返回 404。当前通知读取直接查询 MySQL。页面入口为 `/notifications`，提供刷新、加载更多、单条/全部已读和删除；原 `/messages` 私信页面仍是独立的待接入能力。

## 数据表与一致性

启动迁移业务表和 `video_counters`。三类互动在同一事务中提交业务事实和计数变更；视频详情和各列表整页批量读取计数，个人互动状态继续查询事实关系。

点赞接口响应为 `message`、`is_liked`、`changed`，收藏为 `is_favorited`、`changed`；写接口不再返回同步总计数。前端点击后本地加减一次，成功只确认状态，确定失败回滚。事务提交后计数同步生效。

视频与点赞、收藏、评论、计数表之间有真实外键，删除视频会清理关联数据；不会为已删除视频重建计数。存量库必须先停写并执行 `go run ./cmd/migrate-counters -offline`，未初始化投影时服务拒绝启动。旧版本升级需先停写并处理未送达通知，详见 [互动计数设计](异步互动计数设计.md)。
