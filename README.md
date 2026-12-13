# dojou

**A programmable text input server.**

dojou は、入力アプリと変換エンジンをつなぐテキスト入力サーバーです。手元の Mac で動作します。
入力アプリを変えずに、変換エンジンを切り替えられます。プロジェクトの専門用語を辞書として共有することもできます。

## Features

- **共通 API** — 入力アプリはどのエンジンにも同じ API でキー入力を送り、未確定文字列・候補・確定文字列を受け取れます。
- **エンジン管理** — CLI で稼働状況の確認、接続の診断、エンジンの切り替えができます。
- **辞書管理** — ローカルファイルや Git リポジトリから辞書を取り込めます。Git の場合はコミットを指定して同じ辞書を再現できます。

## Getting Started

Apple Silicon 搭載の Mac で Homebrew を使ってインストールします。
初回リリースが tap に反映されるまでは、開発版を `brew install --HEAD dojou-dev/tap/dojou` でインストールしてください。

```sh
brew install dojou-dev/tap/dojou  # 安定版
dojou version
dojou engine list
```

[対応エンジン](#ecosystem)の手順に沿って、使いたいエンジンを準備します。
既定は Mozc です。別のエンジンを使う場合は、起動前に `dojou engine use <engine>` で選択します。

```sh
brew services start dojou
dojou engine doctor
```

日本語入力を試すには、[Yanagi](https://github.com/dojou-dev/yanagi) をインストールして macOS の入力ソースに追加します。

## Usage

現在、`dojou dict` が対応しているのは Mozc だけです。
専門用語を登録するには、読み・表記・品詞をタブで区切り、UTF-8 で `project.tsv` に保存します。

```sh
dojou dict add project ./project.tsv
dojou dict list
dojou dict sync
```

`dojou engine` は使用中のエンジン名を表示します。`dojou engine list` では使用中のエンジンに `*` が付きます。

準備済みの Karukan を選択します。dojou を再起動すると Karukan に切り替わります。

```sh
dojou engine
dojou engine info
dojou engine doctor karukan
dojou engine use karukan
brew services restart dojou
```

## Ecosystem

- [Yanagi](https://github.com/dojou-dev/yanagi) — macOS 向け日本語入力アプリ。dojou のリファレンスクライアントです。
- [Mozc](https://github.com/dojou-dev/mozc-server-macos) — 変換サーバーのインストールと起動手順
- [Karukan](https://github.com/dojou-dev/karukan-server-macos) — 変換サーバーと辞書・モデルの準備手順

独自のクライアントからは Unix ドメインソケット経由で gRPC を利用できます。
[変換](api/conversion.proto)・[エンジン管理](api/engine.proto)・[辞書管理](api/dictionary.proto)・[設定](api/settings.proto)の各 API を参照してください。

## License

dojou は [MIT License](LICENSE) で配布しています。Mozc のスキーマから生成した Go コードには [BSD 3-Clause License](LICENSE-Mozc) が適用されます。バイナリを再配布する際は `LICENSE-Mozc` を同梱してください。
