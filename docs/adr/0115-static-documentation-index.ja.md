---
status: accepted
date: 2026-12-06
deciders: [maintainers]
tags: [documentation, deployment]
---

# ADR-0115: 静的な文書目次から正本の Markdown へリンクする

## 状態

accepted

## 背景

[ADR-0011 (docs-as-canonical-source)](0011-docs-as-canonical-source.ja.md) はリポジトリの Markdown
を文書の正本と定め、[ADR-0107 (docs-via-github-pages)](0107-docs-via-github-pages.ja.md) は `docs/`
を GitHub Pages で公開する。React 製の文書ビューアーは GitHub の Markdown 表示と役割が重なり、独自の依存関係、
ビルド、テスト、配信検査を必要とする。読者には引き続き一覧の入口、生成されたリファレンス HTML、
共有済みのポータル URL からたどれるリンクが必要である。

## 決定

配信時に `docs/portal/docs.json` から小さな静的目次を生成する。英語と日本語の Markdown は、
配信対象コミットの GitHub 上にある正本へリンクする。生成済みリファレンス HTML は Pages で公開し、
既存のポータルのハッシュ経路とガイドの直接 URL を維持する。`docs-viewer/` アプリケーションと、
その専用ビルド・検査経路を撤去する。

これは ADR-0011 の生成ポータルと ADR-0107 の Pages サイトが正本を提示する方法を具体化する。
Markdown を正本とする判断と Pages を使う判断は継続する。

## 影響

### ポジティブな影響

- 読者は別のクライアント側レンダラーを介さず、正本の Markdown を開ける。
- ポータルに React の依存関係とビューアーのビルドが不要になる。
- 既存のマニフェストと生成済みリファレンスへのリンクをナビゲーションの元として使い続ける。

### ネガティブな影響

- 目次から Markdown を読むには、GitHub 上のリポジトリにアクセスできる必要がある。
- 一連の閲覧で Pages と GitHub の二つのオリジンを使う。
- 古い URL を維持するため、ガイドの直接参照用コピーを引き続き生成する。
- Pages の配信物にはガイドのコピーを含む `docs/` が残る。非公開プロジェクトへ適用する際は、
  リポジトリの閲覧権限とは別に Pages の公開範囲を確認する必要がある。

## 検討した代替案

### React ビューアーを維持する

ページ内表示と検索を保てる一方、もう一つの Markdown 表示基盤とその保守費用が残る。

### 別のクライアントまたは静的サイトジェネレーターで Pages 上に Markdown を表示する

閲覧元を一つにできる一方、GitHub が正本を表示できる状態で別の表示基盤へ置き換えることになる。
