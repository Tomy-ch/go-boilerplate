# Inquiry — Usecase Spec

> 問い合わせの usecase spec。利用者の投稿 / 履歴 / stream ticket 発行、運営側の一覧 / 履歴 / 回答 / feed ticket 発行を扱う。
> Realtime Delivery（[`docs/design/realtime-delivery.md`](../../design/realtime-delivery.md)）への変換（realtime adapter）は
> この usecase package の内側に置き、機構側は問い合わせの語彙を知らない（[ADR-0071 (realtime-delivery-driving-mechanism)]）。
> HTTP のワイヤ契約（path / status / query の形）は `openapi/openapi.yaml` が正本であり、ここには置かない。

## Overview

利用者は自分の問い合わせだけを投稿・閲覧・購読できる。最初の投稿で active な問い合わせを取得または作成し、以降の投稿は同じ
問い合わせに append する。運営（admin ロール）は問い合わせの一覧・履歴・回答を扱い、一覧画面の更新は組織単位の feed stream を
購読して受け取る。

投稿と回答は同じ手順で 2 つの outbox 行を同一 tx に emit する: 問い合わせ stream 宛ての `inquiry.message.created.v1`
（会話画面へ）と、feed stream 宛ての軽量な `inquiry.thread.updated.v1`（一覧画面へ）。1 event = 1 stream を守るため、
2 つの destination には 2 つの event を出す。連番は Realtime Delivery の `SequenceAllocator` が stream ごとの行（会話 stream は
問い合わせ ID、feed は feed ID）から採番し、行ロックを commit まで保持する。連番はどの集約の field でもない。

投稿と回答はクライアントの timeout 後再送でメッセージを二重に生まないよう idempotency middleware に opt-in する
（[ADR-0067 (idempotency-orthogonal-concerns)] のとおり handler ごとに独立）。

## Interface

```yaml
package: internal/usecase/inquiry
interface: Usecase
methods:
  - name: AppendMessage      # 利用者の投稿。active な問い合わせを取得または作成して append
    signature: AppendMessage(ctx context.Context, params AppendMessageParams) (MessageView, error)
  - name: GetHistory         # 利用者の履歴（自分の問い合わせ、sequence 昇順 keyset）。streamCursor 付き
    signature: GetHistory(ctx context.Context, params HistoryParams) (*HistoryView, error)
  - name: IssueStreamTicket  # 利用者の会話 stream 用 ticket
    signature: IssueStreamTicket(ctx context.Context, params IssueStreamTicketParams) (TicketView, error)
  - name: ListInquiries      # 運営の一覧（updatedAt desc keyset）。feed の streamCursor 付き
    signature: ListInquiries(ctx context.Context, authn *auth.Authn, params ListInquiriesParams) (*InquiryListView, error)
  - name: GetInquiryHistory  # 運営の履歴（任意の問い合わせ）。streamCursor 付き
    signature: GetInquiryHistory(ctx context.Context, authn *auth.Authn, params OperatorHistoryParams) (*HistoryView, error)
  - name: Reply              # 運営の回答（append）
    signature: Reply(ctx context.Context, authn *auth.Authn, params ReplyParams) (MessageView, error)
  - name: IssueFeedTicket    # 運営の feed stream 用 ticket
    signature: IssueFeedTicket(ctx context.Context, authn *auth.Authn) (TicketView, error)
```

購読の権利の失効は、退会の API と worker だけが使う。worker に ticket の発行の依存を持ち込まないよう、独立した
インターフェースに分ける（`outbox.GCUsecase` と同じ形）。

```yaml
package: internal/usecase/inquiry
interface: RevocationUsecase
methods:
  - name: RevokeStreamAccess  # 利用者の会話 stream と feed の、発行済み ticket の無効化と接続の切断
    signature: RevokeStreamAccess(ctx context.Context, userID uuid.UUID) error
```

## DTOs

```yaml
input:
  - struct: AppendMessageParams
    fields:
      - name: UserID          # 認証済みの内部ユーザー ID（IdentityResolver 解決済み）
        type: uuid.UUID
      - name: Body
        type: string
  - struct: HistoryParams
    fields:
      - name: UserID
        type: uuid.UUID
      - name: AfterSequence   # keyset cursor。nil は先頭から
        type: "*int64"
      - name: First           # 要求された取得件数。nil や範囲外は既定値・上限に丸める
        type: "*int"
  - struct: IssueStreamTicketParams
    fields:
      - name: UserID
        type: uuid.UUID
      - name: Subject
        type: string
  - struct: ListInquiriesParams
    fields:
      - name: Cursor          # keyset cursor（updatedAt, id）と取得件数。nil は不正な入力。先頭ページは境界を持たない Cursor で表す
        type: "*paging.Cursor"
  - struct: OperatorHistoryParams
    fields:
      - name: InquiryID
        type: uuid.UUID
      - name: AfterSequence
        type: "*int64"
      - name: First           # 要求された取得件数。nil や範囲外は既定値・上限に丸める
        type: "*int"
  - struct: ReplyParams
    fields:
      - name: InquiryID
        type: uuid.UUID
      - name: OperatorID      # 回答者（admin ロールの内部ユーザー ID）
        type: uuid.UUID
      - name: Body
        type: string

output:
  - struct: MessageView
    fields:
      - name: ID
        type: uuid.UUID
      - name: InquiryID
        type: uuid.UUID
      - name: AuthorKind
        type: string          # "user" | "operator"
      - name: Body
        type: string
      - name: Sequence
        type: int64
      - name: CreatedAt
        type: time.Time
  - struct: HistoryView
    fields:
      - name: InquiryID
        type: uuid.UUID
      - name: Messages
        type: "[]MessageView"
      - name: NextAfterSequence   # 次ページの cursor。無ければ nil
        type: "*int64"
      - name: StreamCursor        # 問い合わせ stream の現在位置。Messages はこれ以下の sequence だけを含む
        type: int64
  - struct: TicketView
    fields:
      - name: Ticket              # 生値。応答本文にのみ載せ、log / trace へは出さない
        type: string
      - name: StreamID            # 接続先 stream（問い合わせ ID または feed ID）
        type: string
      - name: ExpiresAt
        type: time.Time
  - struct: InquiryListView
    fields:
      - name: Items
        type: "[]InquirySummaryView"   # { ID, UserID, UpdatedAt, CreatedAt }
      - name: NextCursor          # 次ページの不透明カーソル。無ければ nil
        type: "*string"
      - name: StreamCursor        # feed stream の現在位置。Items より先に読むため、Items はこれより後の更新を含み得る
        type: int64
```

## Dependencies

```yaml
- name: tx.Manager                        # 投稿 / 回答の業務 tx（採番 + 追加 + emit）。履歴も同じ tx 境界で読む
- name: clock                             # boundary.Clock（updatedAt / createdAt）
- name: inquiry.Repository                # FindByID / FindActiveByUserID / LockByID / CreateIfAbsent / Update / CreateMessage / ListMessages / ListForOperator
- name: user.Repository                   # FindByID（ticket の発行の前に、退会していないことを確かめる）
- name: realtime.SequenceAllocator        # boundary/realtime。Allocate(streamID)（行ロックを commit まで保持）/ Current(streamID)（現在位置の読み出し）
- name: outbox.EmitUsecase                # 2 行 emit（realtime channel、ordering_key / ordering_sequence 付き）
- name: realtime.TicketIssuer             # internal/usecase/realtime（機構の usecase）。subject × destination × scope × expiry に bind した ticket を発行し boundary/realtime.StreamTicketStore へ保存する
- name: realtime.AccessRevoker            # internal/usecase/realtime。ticket を無効にし、開いている接続を閉じるよう伝える（RevocationUsecase）
- name: auth.SubjectFinder                # boundary/auth。内部ユーザーから subject を引く（RevocationUsecase）
- name: authz.Authorizer                  # 運営操作の admin ロール判定
- name: observability.TracerFactory
- name: pkg/uuid                          # id の UUIDv7 採番
```

## Workflow

```yaml
- method: AppendMessage
  tx_required: true
  steps:
    - "txm.Do 内で: inquiryRepo.FindActiveByUserID(UserID)。あれば inquiryRepo.LockByID で排他ロックして読み直す。無ければ inquiry.New で候補を鋳造し inquiryRepo.CreateIfAbsent（返った行はその文がロックを取っている）"
    - "CreateIfAbsent は一意インデックスが単一文の中で裁定するため、作成が並行して競合しても一意制約違反を上げず、勝ったほうの問い合わせを返す（docs/spec/usecase/cart.md の MergeOnLogin と同じ扱い）"
    - "取得または作成した問い合わせに対して、同じ txm.Do 内で:"
    - "  author = NewAuthor(user, UserID)"
    - "  ① seq = seqAlloc.Allocate(inquiry.ID)（会話 stream の連番。行ロックは commit まで保持。同一問い合わせへの並行投稿は、手前の問い合わせの行のロックで直列化済み）"
    - "  ② message id を UUIDv7 で生成し、inquiry.AppendMessage(id, {author, Body, seq}, now) で鋳造して repo.CreateMessage"
    - "  ③ AppendMessage が決めた updatedAt を repo.Update で永続化"
    - "  ④ feedSeq = seqAlloc.Allocate(feedID)（feed stream の連番。組織全体の投稿・回答はここで直列化する）"
    - "  ⑤ repo.ListMessages で追加した 1 通を読み直す（作成日時は DB が刻むため）。読めなければ、発行せずに失敗する"
    - "  ⑥ emit.Emit(inquiry.message.created.v1; channel=realtime, ordering_key=inquiry.ID, ordering_sequence=seq, payload={messageId, inquiryId, author{kind}, body, sequence, createdAt})"
    - "  ⑦ emit.Emit(inquiry.thread.updated.v1; channel=realtime, ordering_key=feedID, ordering_sequence=feedSeq, payload={inquiryId, userId, sequence=seq, updatedAt})"
    - 読み直したメッセージを MessageView へ写像して返す
  calls:
    - tx.Manager.Do
    - inquiry.Repository.FindActiveByUserID
    - inquiry.Repository.LockByID
    - inquiry.New
    - inquiry.Repository.CreateIfAbsent
    - realtime.SequenceAllocator.Allocate
    - inquiry.Inquiry.AppendMessage
    - inquiry.Repository.CreateMessage
    - inquiry.Repository.Update
    - inquiry.Repository.ListMessages
    - outbox.EmitUsecase.Emit
    - clock.Now
  errors:
    - ErrEmptyBody / ErrBodyTooLong → 422
    - 読み直しで追加したメッセージが見つからない → 500（読み直しそのものの失敗は、そのまま伝播する）

- method: GetHistory
  tx_required: true          # 読み取りのみの tx。cursor を先に読み、その位置までの messages を読む
  steps:
    - "txm.Do 内で（読み取りのみ）:"
    - "  ① inquiryRepo.FindActiveByUserID(UserID)。無ければ空の HistoryView（InquiryID ゼロ値、StreamCursor 0）を返す"
    - "  ② limit = First を丸めた件数（既定 50、上限 200）"
    - "  ③ cursor = seqAlloc.Current(inquiry.ID)（会話 stream の現在位置）。未採番なら、messages を読まずに、InquiryID だけを持つ空の HistoryView（StreamCursor 0）を返す"
    - "  ④ repo.ListMessages(inquiry.ID, AfterSequence, upTo=cursor, limit+1)"
    - "  ⑤ StreamCursor = cursor"
    - "  ⑥ limit を超えた分があれば切り詰め、残した最後の位置を NextAfterSequence にする。無ければ nil"
    - HistoryView へ写像して返す
  calls:
    - tx.Manager.Do
    - inquiry.Repository.FindActiveByUserID
    - realtime.SequenceAllocator.Current
    - inquiry.Repository.ListMessages
  errors:
    - なし（自分の問い合わせしか読めない構造のため 403 は生じない）

- method: IssueStreamTicket
  tx_required: false
  steps:
    - "inquiryRepo.FindActiveByUserID(UserID)。無ければ ErrNotFound（購読する問い合わせが無い）"
    - "userRepo.FindByID(UserID)。退会していれば ErrNotFound（問い合わせを見つけた後に確かめる）"
    - "cursor = seqAlloc.Current(inquiry.ID)（未採番なら 0）"
    - "ticket = ticketIssuer.Issue(subject=Subject, destination=inquiry.ID, scope=inquiry:read, initialCursor=cursor)。初期位置は発行時点の会話 stream の現在位置"
    - TicketView（生値・StreamID・ExpiresAt）へ写像して返す。生値は log / trace に出さない
  calls:
    - inquiry.Repository.FindActiveByUserID
    - user.Repository.FindByID
    - realtime.SequenceAllocator.Current
    - realtime.TicketIssuer.Issue
  errors:
    - ErrNotFound → 404

- method: ListInquiries
  tx_required: false
  steps:
    - "authz.Authorize(authn, admin)"
    - "ページの Cursor を検証する。nil と、境界を解けないものは ErrInvalidArgument"
    - "streamCursor = seqAlloc.Current(feedID)（未採番なら 0）。一覧より先に読む"
    - "inquiryRepo.ListForOperator(境界, Cursor.Limit()+1)"
    - "Cursor.Limit() を超えた分を切り詰め、残した最後の行から NextCursor を決める。残る行が無ければ NextCursor は nil"
    - InquiryListView へ写像して返す
  calls:
    - authz.Authorizer.Authorize
    - realtime.SequenceAllocator.Current
    - inquiry.Repository.ListForOperator
  errors:
    - authn が nil なら ErrUnauthenticated → 401
    - ErrPermissionDenied → 403
    - ErrInvalidArgument → 400

- method: GetInquiryHistory
  tx_required: true          # 読み取りのみの tx（GetHistory と同じ手順）
  steps:
    - "authz.Authorize(authn, admin)"
    - "txm.Do 内で repo.FindByID(InquiryID) → GetHistory の ②〜⑥ と同じ手順"
    - HistoryView へ写像して返す
  calls:
    - authz.Authorizer.Authorize
    - tx.Manager.Do
    - inquiry.Repository.FindByID
    - realtime.SequenceAllocator.Current
    - inquiry.Repository.ListMessages
  errors:
    - authn が nil なら ErrUnauthenticated → 401
    - ErrPermissionDenied → 403
    - ErrNotFound → 404

- method: Reply
  tx_required: true
  steps:
    - "authz.Authorize(authn, admin)"
    - "author = NewAuthor(operator, OperatorID)"
    - "txm.Do 内で: repo.LockByID(InquiryID) → AppendMessage の ①〜⑦ と同じ手順（送り手だけが author に替わる）"
    - 読み直したメッセージを MessageView へ写像して返す
  calls:
    - authz.Authorizer.Authorize
    - tx.Manager.Do
    - inquiry.Repository.LockByID
    - realtime.SequenceAllocator.Allocate
    - inquiry.Inquiry.AppendMessage
    - inquiry.Repository.CreateMessage
    - inquiry.Repository.Update
    - inquiry.Repository.ListMessages
    - outbox.EmitUsecase.Emit
    - clock.Now
  errors:
    - authn が nil なら ErrUnauthenticated → 401
    - ErrPermissionDenied → 403
    - ErrNotFound → 404
    - ErrEmptyBody / ErrBodyTooLong → 422
    - 読み直しで追加したメッセージが見つからない → 500（読み直しそのものの失敗は、そのまま伝播する）

- method: IssueFeedTicket
  tx_required: false
  steps:
    - "authz.Authorize(authn, admin)"
    - "cursor = seqAlloc.Current(feedID)（未採番なら 0）"
    - "ticket = ticketIssuer.Issue(subject=authn.Subject, destination=feedID, scope=inquiry-feed:read, initialCursor=cursor)。初期位置は発行時点の feed の現在位置"
    - TicketView へ写像して返す
  calls:
    - authz.Authorizer.Authorize
    - realtime.SequenceAllocator.Current
    - realtime.TicketIssuer.Issue
  errors:
    - authn が nil なら ErrUnauthenticated → 401
    - ErrPermissionDenied → 403
```

### RevokeStreamAccess

```yaml
- method: RevokeStreamAccess
  tx_required: false
  steps:
    - "subjects.FindSubjectsByUserID(userID)。失敗したら、失効を試みずに返す"
    - "repo.FindActiveByUserID(userID)。ErrNotFound なら feed だけを対象にする。それ以外の失敗でも feed は失効させる"
    - "subject × stream の組ごとに realtime.AccessRevoker.Revoke。1 件の失敗で止めず、失敗をまとめて返す"
  calls:
    - auth.SubjectFinder.FindSubjectsByUserID
    - inquiry.Repository.FindActiveByUserID
    - realtime.AccessRevoker.Revoke
  errors:
    - 各呼び出しの失敗を伝播
```

## Notes

- **realtime adapter の置き場所。** feature event → `DeliveryEvent` の変換（destination の決定、event type、payload の組み立て、
  `SequenceAllocator` からの採番、ordering_key / ordering_sequence の付与）は `internal/usecase/inquiry/` 内の adapter が担う。
  Realtime Delivery 側の package は `inquiry` を import しない（architecture test で強制。
  [ADR-0071 (realtime-delivery-driving-mechanism)]）。
- **author に主体 ID を載せない。** `inquiry.message.created.v1` の `author` は `kind` だけを持つ。会話画面は
  「利用者か回答者か」しか必要とせず、主体 ID を配ると宛先の識別子が stream の外へ広がる。
- **2 つの destination。** 会話画面は問い合わせ stream（`streamId` = 問い合わせ ID）、一覧画面は組織 feed stream（`streamId` =
  feed ID、単一組織のため固定値 1 つ）を購読する。1 event = 1 stream を守るため 2 行 emit し、連番は `SequenceAllocator` の
  stream ごとの行から採番する。feed の行は組織で 1 つなので、feed の採番は組織内のあらゆる投稿・回答を直列化する
  （[ADR-0072 (postgres-state-dynamodb-eventlog)] の「1 stream の書き込みは 1 行で直列化する」がそのまま feed に当たる。
  sample の規模では見えない制約で、feed をシャーディングする設計はこの spec の範囲外）。feed の event は本文を持たない軽量なもの
  （`inquiryId / userId / sequence / updatedAt`）。
- **最初の投稿の競合。** 同じ利用者の初回投稿が並行しても、`CreateIfAbsent` は一意インデックスが単一文の中で裁定する
  形なので一意制約違反を上げない。負けた側にはその文が勝ったほうの行を返すため、トランザクションは中断せず、
  この競合ではどちらの投稿も失敗しない（`docs/spec/usecase/cart.md` の「引き継ぎ先を『無ければ作る』で確保する」と同じ。存在確認と
  作成を分けると、その間に他の要求が作った場合に 23505 でトランザクションごと中断してしまう）。
  `tx.Manager.Do` の自動 retry は serialization failure / deadlock だけが対象で UNIQUE 違反は対象外であり、
  さらに `idempotency.Run` の内側では `Manager.Do` が外側の tx を再利用するため、usecase が自前で tx をやり直しても
  新しい tx は取れない。この経路で UNIQUE 違反に頼る設計を採ってはならない。
- **追加のロックの順。** 投稿と回答は、問い合わせの行 → 会話の採番の行 → feed の採番の行の順でロックし、時刻もロックの後に
  取る（[ADR-0036 (ordered-pessimistic-row-locks)]）。ロックなしで読むと、並行する追加が確定した updatedAt を知らずに、古い時刻で
  上書きする。feed の event の発生時刻は、保持期限の判定に使うので、据え置くことのある updatedAt ではなく、メッセージの
  作成日時にする。
- **streamCursor と snapshot。** History は先に `SequenceAllocator.Current` で stream の現在位置（cursor）を読み、次に
  `sequence <= cursor` で messages を読む。採番の行ロックが commit まで保持されるため、cursor = c を読めた時点で sequence ≤ c の
  message はすべて commit 済みであり、c より大きいものは除外する——既定の READ COMMITTED（文ごとに snapshot）のままで
  「cursor と messages を同一 snapshot で読んだ」のと等価になる。分離レベルの変更も単一 SQL 化も要らない。クライアントは
  この値を `after` にして接続すれば、History 取得と SSE 接続の間の event を取りこぼさない（親 issue 受入基準）。
- **一覧の streamCursor。** 一覧は更新される行を読むので、履歴のように `sequence <= cursor` で絞れない。feed の位置を先に
  読み、取りこぼしを無くす。行が先の通知を既に反映していることがあるので、クライアントは通知を読み直しの合図として扱う。
  購読には最初のページの値を使い、410・RESYNC の後は一覧を最初から読み直す。
- **認可の場所。** 利用者は `UserID` で自分の問い合わせに閉じ（構造的に他者の問い合わせへ到達しない）、運営は `authz` で
  admin ロールを判定する。ticket 発行時に認可した subject × destination を Realtime Delivery が保持し、Streamer は認可を
  行わない（[ADR-0074 (query-ticket-stream-authentication)]）。
- **失効の呼び出し。** 利用者が退会したら、その利用者の全 subject について、会話 stream と feed の購読の権利を
  `RevokeStreamAccess` で失効させる。いつ呼ぶかは `docs/spec/usecase/user.md` の `DeleteUser` に書く。feed を含めるのは、
  運営の利用者も退会するため。購読していない利用者の失効は何も起こさない。運営の admin ロールを
  剥奪する書き込み経路は現時点で存在しない（`internal/usecase/user/role` は読み取りのみ）ため呼び出し元も存在しない。
  剥奪経路を追加する変更は、同時に feed stream について失効 seam を呼ぶ義務を負う。
- **idempotency。** `AppendMessage` と `Reply` の handler は idempotency middleware に opt-in する。Idempotency-Key の scope は
  認証済み主体。同じキーの初回がまだ処理中なら、再送はその完了を待ち、待ちきれなければ 409 になる。
- **placeholder。** feed ID は単一組織の固定値。組織が複数になれば `ListInquiries` / `IssueFeedTicket` に組織の軸が入る。

[ADR-0036 (ordered-pessimistic-row-locks)]: ../../adr/0036-ordered-pessimistic-row-locks.md
[ADR-0067 (idempotency-orthogonal-concerns)]: ../../adr/0067-idempotency-orthogonal-concerns.md
[ADR-0071 (realtime-delivery-driving-mechanism)]: ../../adr/0071-realtime-delivery-driving-mechanism.md
[ADR-0072 (postgres-state-dynamodb-eventlog)]: ../../adr/0072-postgres-state-dynamodb-eventlog.md
[ADR-0074 (query-ticket-stream-authentication)]: ../../adr/0074-query-ticket-stream-authentication.md
