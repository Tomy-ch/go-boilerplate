# Health Check — Usecase Spec

> 既存実装（`internal/usecase/healthcheck`）を spec 化したもの。手書き実装から逆生成した現状仕様。
> domain 集約を持たないシステム系 usecase。永続化集約ではなく system query（DB 死活）を参照するため domain.md は持たない。

## Overview

ヘルスチェックユースケースは、アプリケーションとデータベースの健全性を確認する。アプリケーション時刻（`clock`）、DB 死活情報（system query）、任意の依存の状態（`Probe`）を集め、健全性ステータス（`ok` / `degraded`）を含む DTO を返す。DB チェックに失敗した場合は nil の DTO とエラーを返す（DTO は参照しない）。任意の依存の失敗はエラーにせず、`degraded` として返す。

ドメイン集約を介さず system query を直接参照する点で通常の集約系 usecase と異なる（read-only・トランザクション不要）。

## Interface

```yaml
package: internal/usecase/healthcheck
name: Usecase
methods:
  - name: CheckHealth
    signature: CheckHealth(ctx context.Context) (*DTO, error)
```

## DTOs

```yaml
- name: DTO
  description: システムの健全性を表す。Status は定数 Ok="ok" / Degraded="degraded" のいずれか。
  fields:
    - name: Status
      type: string
    - name: ApplicationTime
      type: time.Time
    - name: DBHealthCheck
      type: query.DBHealth
    - name: Dependencies
      type: "[]DependencyStatus"   # Probe が 1 つも無ければ nil
- name: DependencyStatus
  description: 任意の依存 1 つの状態。Status は Ok / Degraded のいずれか。
  fields:
    - name: Name
      type: string
    - name: Status
      type: string
- name: query.DBHealth
  description: DB 死活情報（query サブパッケージで定義、system query が返す）。
  fields:
    - name: Ready
      type: bool
    - name: RespondedAt
      type: time.Time
    - name: Latency
      type: time.Duration
```

## Dependencies

```yaml
- tracer            # observability.TracerFactory -> LayerTracer
- clock             # boundary/clock.Clock
- db_system_cqrs   # healthcheck/query.DBSystemCqrs（DB 死活を確認する system query）
- probes            # []Probe。任意の依存の確認（名前と Check）。0 個でもよい
```

## Workflow

### CheckHealth

```yaml
tx_required: false
steps:
  - clock.Now でアプリケーション時刻を取得
  - db_system_cqrs.CheckDBHealth で DB 死活情報を取得
  - DB の確認には 1 秒の期限を付けた ctx を渡す。超えたら利用不可のエラーになる（HTTP では 503）
  - エラー時は nil の DTO とエラーを返す（DTO は参照しない。Probe は実行しない）
  - Probe を順にすべて実行する。1 つごとに 1 秒の期限を付けた ctx を渡し、Check がエラーを返したら失敗とする
  - Probe が 1 つでも失敗すれば Status=Degraded、すべて成功するか Probe が無ければ Status=Ok
  - Status + ApplicationTime + DBHealthCheck + Dependencies を設定した DTO を返す
calls:
  - clock.Now
  - db_system_cqrs.CheckDBHealth
  - Probe.Check
errors:
  - db_system_cqrs.CheckDBHealth のエラーをそのまま伝播（DTO は nil）
  - Probe の失敗はエラーにしない
```
