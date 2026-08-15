# sqlite-mysql-server

一个基于 Go 实现的 **SQLite ↔ MySQL 协议桥接服务器**。它把任意一个 SQLite 数据库文件包装成一个 MySQL 兼容的数据库，使任何支持 MySQL 协议的客户端（`mysql` CLI、MySQL Workbench、各类 ORM、BI 工具等）都可以直接连接并查询 SQLite 中的数据。

底层基于 [dolthub/go-mysql-server](https://github.com/dolthub/go-mysql-server) 实现 MySQL 协议与 SQL 解析，数据存取则通过 [mattn/go-sqlite3](https://github.com/mattn/go-sqlite3) 完成。

## 功能特性

- **MySQL 协议**：监听 TCP 端口，完整实现 MySQL 客户端/服务端握手、鉴权与查询协议。
- **零迁移**：直接读取现有 SQLite 文件，无需导入导出，原文件始终是唯一数据源。
- **只读 / 可写模式**：
  - 默认只读模式：SQLite 以 `mode=ro` 打开，物理上禁止任何写入。
  - `-w` 可写模式：支持 `INSERT` / `UPDATE` / `DELETE` / `TRUNCATE`，每次语句自动包裹在事务中保证原子性。
- **动态表发现**：通过 `sqlite_master` 自动枚举数据库中的表，建表后无需重启即可被查询。
- **类型映射**：根据 SQLite 声明类型推断 MySQL 类型（`INT`→BIGINT、`REAL/FLOAT/DOUBLE/NUMERIC/DECIMAL`→DOUBLE、`BOOLEAN`→BOOL、`BLOB`→LONGBLOB、其余→LONGTEXT）。
- **主键识别**：通过 `PRAGMA table_info` 读取主键信息；无主键表在更新/删除时按全列匹配定位行。
- **用户认证**：内置 MySQL 账号体系，通过命令行指定的用户名/密码进行鉴权。

## 架构

```
┌────────────────────────────────────────────────┐
│               MySQL 客户端                       │
│   (mysql CLI / Workbench / ORM / BI 工具)      │
└──────────────────────┬─────────────────────────┘
                       │ MySQL 协议 (TCP)
┌──────────────────────▼─────────────────────────┐
│   go-mysql-server 引擎                          │
│   - 协议解析 / 鉴权                             │
│   - SQL 解析与优化器                            │
│   - 内置 MySQL 系统库 (mysql.*)                 │
└──────────────────────┬─────────────────────────┘
                       │ sql.Table / RowIter 接口
┌──────────────────────▼─────────────────────────┐
│   sqlite_backend 包                              │
│   DatabaseProvider → Database → Table           │
│   - 表/列 Schema 反射                           │
│   - 只读迭代器 rowIter                          │
│   - 可写编辑器 editor（事务包装）                │
└──────────────────────┬─────────────────────────┘
                       │ database/sql + go-sqlite3
┌──────────────────────▼─────────────────────────┐
│               SQLite 数据库文件                  │
└─────────────────────────────────────────────────┘
```

## 目录结构

```
SqliteServer/
├── main.go                    # 入口：参数解析、引擎装配、鉴权、服务器生命周期
├── go.mod / go.sum            # Go 模块依赖
└── sqlite_backend/
    ├── provider.go            # DatabaseProvider：把单个 SQLite 文件暴露为一个数据库
    ├── database.go            # Database：表枚举、视图/触发器接口占位
    ├── table.go               # Table：Schema 反射、分区、只读查询与可写编辑
    ├── schema.go              # SQLite 声明类型 → go-mysql-server 类型映射、标识符引用
    └── rowiter.go             # rowIter：流式读取查询结果并做类型转换
```

## 环境要求

- Go 1.23 或更高版本
- C 编译器（`go-sqlite3` 需要 cgo，如 `gcc`/`clang`）
- 一个现有的 SQLite 数据库文件

## 构建

```bash
go build -o sqlite-mysql-server .
```

## 使用方法

```bash
./sqlite-mysql-server \
  -db /path/to/database.db \
  -user myuser \
  -password mypassword \
  [-addr :3306] \
  [-name mydb] \
  [-w]
```

### 参数说明

| 参数 | 必填 | 默认值 | 说明 |
|------|------|--------|------|
| `-db` | 是 | — | SQLite 数据库文件路径 |
| `-user` | 是 | — | 授予的 MySQL 用户名 |
| `-password` | 是 | — | 对应用户的密码 |
| `-addr` | 否 | `:3306` | 监听地址，如 `0.0.0.0:3306`、`127.0.0.1:13306` |
| `-name` | 否 | 文件名去扩展名 | 暴露给 MySQL 客户端的数据库名 |
| `-w` | 否 | 关闭 | 启用写入（INSERT/UPDATE/DELETE/TRUNCATE），默认只读 |

> 用户名会同时注册为 `localhost` 与任意主机（`%`）的超级用户。

### 连接示例

```bash
# 假设监听在 :3306，数据库名为 mydb
mysql -h127.0.0.1 -P3306 -umyuser -pmypassword mydb
```

连接成功后即可像使用 MySQL 一样查询：

```sql
USE mydb;
SHOW TABLES;
SELECT * FROM users WHERE age > 18;
```

## 支持的 SQL

引擎由 go-mysql-server 提供，大部分常用查询语句可用：`SELECT`、`JOIN`、`WHERE`、`ORDER BY`、`GROUP BY`、`HAVING`、聚合函数、子查询、`SHOW TABLES` / `SHOW DATABASES`、`DESCRIBE` 等。

### 已知限制

- **不支持 DDL**：`CREATE TABLE`、`ALTER TABLE`、`DROP TABLE` 会因数据库以只读模式打开而失败；请在 SQLite 侧维护表结构。
- **不支持视图**：`CREATE VIEW` 被明确拒绝（`ErrUnsupportedFeature`）。
- **不支持触发器创建**：`CREATE TRIGGER` 被拒绝；SQLite 原生触发器由底层文件自行处理，本层不跟踪。
- **写入仅限数据操作**：可写模式只支持 `INSERT` / `UPDATE` / `DELETE` / `TRUNCATE`，结构变更仍需通过 SQLite 完成。
- **单数据库**：一次启动只暴露一个 SQLite 文件，`CREATE DATABASE` 等跨库操作不可用。

## 安全说明

- 默认**只读**，即使密码泄露也无法修改底层文件。
- 如需写入能力，请务必通过 `-w` 显式开启。
- 生产环境建议使用 `-addr 127.0.0.1:PORT` 只监听本机，并依赖 SSH 隧道或反向代理暴露服务。

## 许可证

未指定（个人项目）。使用前请确认所依赖的 go-mysql-server（Apache-2.0）、go-sqlite3（MIT）、vitess 等第三方库的许可条款。
