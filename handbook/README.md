# HopAxis 在线与离线手册

[中文指南](https://loong1996.github.io/HopAxis/) · [English](https://loong1996.github.io/HopAxis/en/) · [下载当前正式版的离线手册](https://github.com/Loong1996/HopAxis/releases/latest/download/HopAxis-docs.zip)

离线包解压后打开 `HopAxis-docs/index.html` 或 `HopAxis-docs/en/index.html`。站内图片、章节、搜索、深浅模式均可离线使用。链接到项目源码和外部站点时才需要联网。搜索支持文件名、章节名和环境变量，快捷键为 Ctrl + K 或 ⌘ + K。

## 维护手册

中文与英文入门文档分别在 `zh/` 和 `en/`。两个语言的章节名和顺序由 `scripts/build_handbook.py` 中的 `CHAPTERS` 控制。参考手册从 `docs/` 顶层 Markdown 自动生成，保留原语言。正文不执行嵌入的 HTML，不加载外部图片和第三方字体。截图来自隔离测试中的合成数据。

在项目根目录用 Python 3.10 或以上版本构建。先选新输出目录。构建过程检查内部页面、图片和锚点，生成的 ZIP 包与静态目录逐文件一致。

```sh
work=$(mktemp -d)
python3 -m venv "$work/env"
"$work/env/bin/python" -m pip install --only-binary=:all: --require-hashes -r handbook/requirements.txt
"$work/env/bin/python" scripts/build_handbook.py --version v2.10.0 --out "$work/site" --zip "$work/HopAxis-docs.zip"
```

在安装了 Playwright、Chromium 和 WebKit 的环境中运行 `python3 -B scripts/test_handbook.py "$work/site"`。测试只访问临时回环服务和本地文件。

## 发布

稳定版工作流将 `HopAxis-docs.zip` 列入 `SHA256SUMS`。正式发布成功后，`Publish HopAxis handbook` 下载最近稳定版手册，核对资产和归档清单，再把同一份静态内容部署到仓库的 GitHub Pages。若需重试，可从主分支手动运行该工作流。自行部署时解压同一份手册即可，子目录部署应保留末尾斜杠。
