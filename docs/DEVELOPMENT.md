# 开发指导

## 分支

- `master` 随时可部署。**生产环境只部署 `master`。**
- 每个新功能或修复都从最新的 `master` 开分支:`feat/<名称>`、`fix/<名称>`、`docs/<名称>`。
- 不直接在 `master` 上提交。

## 流程

```bash
git switch master
git pull
git switch -c feat/<名称>
```

开发完成后,下面的检查全部通过才能合并:

```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race ./...
```

改到页面或对外接口时,再实跑一遍确认。然后合并、在合并结果上重跑检查、推送:

```bash
git switch master
git pull
git merge --no-ff feat/<名称>
test -z "$(gofmt -l .)" && go vet ./... && go test -race ./...
git push origin master
git branch -d feat/<名称>
```

## 怎么做一个功能

自底向上,一次一个可运行、可看到结果的小步。

1. 动手前写一份短设计(做什么、不做什么、怎么验证),放在 `docs/superpowers/specs/`。不做分层评审。
2. 先写失败的测试,再写实现。测试不连接真实交易账户。
3. 提交信息用 `feat:`、`fix:`、`docs:` 等前缀。

## 安全

- API key 只从环境变量读取,不写进代码、仓库、日志。
- 目前只允许读操作。任何下单、划转、提现功能,必须先单独写设计并明确同意。

## 技术栈

Go、Rust、C++、Postgres、Docker 编排。用到哪个再引入哪个,目前只有 Go。
