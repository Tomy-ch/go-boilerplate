# Checkout — Usecase Spec

> `POST /v1/purchases`（購入作成）の入口になる合成 usecase の spec。購入の作成と、表示通貨での参考換算額を組み合わせる。
> 購入そのものの規則（在庫・クーポン・金額・在籍）は [`docs/spec/usecase/purchase.md`](./purchase.md) が持つ。

## Overview

購入と為替はどちらも独立した業務ユースケースで、互いを直接呼ばない。checkout はその 2 つを繋ぐ位置に立ち、
購入側は表示通貨も参考換算額も知らない。

checkout は、購入の入力に表示通貨（`DisplayCurrency`）を加えて受け取り、購入の結果に参考換算額（`ReferenceAmount`）を添えて返す。
為替レートは、表示通貨の指定があり、冪等キーの事前の確認が応答もエラーも返さなかったときだけ、冪等性の保護（`RunOnce`）に入る前に 1 回取る。
外部通信の間、トランザクションも冪等キーの行も押さえないためである。レートを取れないことを理由に、購入を失敗させない。

## Interface

```yaml
package: internal/usecase/checkout
interface: Usecase
methods:
  - name: CreatePurchase
    signature: CreatePurchase(ctx context.Context, params CreatePurchaseParams, runOnce RunOnce) (PurchaseView, error)
```

## DTOs

```yaml
input:
  struct: CreatePurchaseParams
  fields:
    - name: UserID / Details / CouponID
      type: 購入の CreatePurchaseParams と同じ（そのまま渡す）
    - name: DisplayCurrency
      type: "*string"        # 参考換算額の表示通貨。nil なら為替を呼ばず、参考換算額を返さない

function:
  name: RunOnce              # 冪等性の保護。handler が渡し、中身は idempotency.Run
  type: func(ctx context.Context, fn func(ctx context.Context) (PurchaseView, error)) (PurchaseView, error)

output:
  struct: PurchaseView
  fields:
    - name: Purchase
      type: purchase.PurchaseView    # 購入の結果。項目は購入の spec が持つ
    - name: ReferenceAmount
      type: "*ReferenceAmountView"   # { Currency string; Amount int64（表示通貨の最小単位）; Rate decimal.Decimal; RateDate string }
```

新しく作成した購入で `ReferenceAmount` が nil になるのは、次の 3 つのどれかである。
完了済みの冪等キーで同じ要求を再送した場合は、保存済みの値がそのまま返る。

- `DisplayCurrency` の指定が無い
- レートを取れなかった
- 換算の結果が、表示通貨の最小単位の整数（int64）に収まらない

## Dependencies

```yaml
- name: purchase.Usecase                 # CreatePurchase（購入の成立）
- name: exchangerate.Gateway             # GetRate（USD → 表示通貨）
- name: idempotency.Deps                 # idempotency.Replay（完了済みの冪等キーの事前の確認）に渡す
- name: observability.TracerFactory
```

丸めと最小単位の桁数は `exchangerate.BuildReferenceAmount` が持つ（[`docs/spec/usecase/exchangerate.md`](./exchangerate.md)）。

## Workflow

```yaml
- method: CreatePurchase
  tx_required: false         # checkout は tx を開かない。冪等キーがあれば RunOnce（idempotency.Run）が最外の tx を開く
  steps:
    - "DisplayCurrency の指定があるときだけ、RunOnce の前に:"
    - "  ① idempotency.Replay で冪等キーを確かめる。完了済みで同じ要求なら、為替を呼ばずに保存済みの応答を返して終わる"
    - "  ② exchangerate.Gateway.GetRate で USD から表示通貨へのレートを取る。失敗はレートなしとして続ける"
    - "  ③ 要求が打ち切られているか期限が切れていれば、購入を始めずに終わる"
    - "RunOnce の中で:"
    - "  ④ purchase.CreatePurchase で購入を作成する"
    - "  ⑤ レートがあれば、確定した合計から参考換算額を計算する（外部通信なし）"
    - 購入の結果と参考換算額の組を返す
  calls:
    - idempotency.Replay                   # パッケージの関数。idempotency.Deps を渡す
    - exchangerate.Gateway.GetRate
    - purchase.Usecase.CreatePurchase
  errors:
    - 完了済みの冪等キーを別の要求に使った → 422（idempotency.ErrKeyReused。①で分かれば為替を呼ばない）
    - レートを取る間に要求が打ち切られた → apperror.ErrCanceled
    - レートを取る間に期限が切れた → 503（apperror.ErrUnavailable）
    - 冪等キーと購入のエラーはそのまま伝播
```

冪等キーの状態によって、レートの扱いと、参考換算額を計算する時が変わる。表示通貨の指定がある場合は次のとおり。
レートを取る間に要求が打ち切られたか期限が切れた場合は、③で終わる。

| 状態 | 為替 | 参考換算額 |
| --- | --- | --- |
| キーがあり、新しい要求 | 1 回呼ぶ | 購入と同じ最外の tx の中で計算し、応答の一部として冪等ストアに保存する |
| キーが無い | 1 回呼ぶ | 購入の commit の後に計算する |
| キーがあり、事前の確認で完了済み | 呼ばない | 保存済みの応答の値を返す |
| キーがあり、レートを取る間に同じ要求の先行が完了 | 1 回呼ぶ | 取ったレートは使わず、保存済みの応答の値を返す |

最外の tx が再試行されても、レートは取り直さない。

## Notes

- 明細は購入の入力で直接受け取る。カートを読まず、購入が成立してもカートを変えない。カートから購入を作る経路は、
  このサンプルに入れない（[`docs/spec/usecase/cart.md`](./cart.md) の Notes）。
- **表示通貨も「同じ要求」の一部である。** 冪等キーの指紋は、本文だけでなく、操作が宣言するパラメータも対象にする。
  同じ認証主体が、保持されている完了済みのキーで再送した時に `displayCurrency` の指定の有無が変われば、本文が同じでも 422 になる。
- 参考換算額は表示専用で、購入のデータには保存しない。冪等キーがあれば、応答の JSON の一部として冪等ストアに残る。
- 丸めは half-up で、決済額（切り捨て）とは規則が分かれる。決済額は課金される権威的な値、参考換算額は表示だけの値で、
  目的が異なるためである（[ADR-0041 (two-scale-quantity-model)]）。

[ADR-0041 (two-scale-quantity-model)]: ../../adr/0041-two-scale-quantity-model.md
