# 随包许可

- 上游 OpenWorker 的 MIT 原文是 [`../upstream/LICENSE`](../upstream/LICENSE)（Copyright (c) 2024 Andrew Ng），随包原样分发，不出现在这里。
- 这里放上游依赖里没有随包附许可全文的补充件，以及说明各自来源的 `SOURCES.md`。
- Python 依赖、二进制轮子与前端包的许可清单由 `scripts/workbench-build.ps1` 从锁定依赖生成并核对（008 的 T702、T715、T745）。

上游在 `pyproject.toml` 里已经做过的取舍沿用：PDF 附件用 BSD 许可的 pdfium（`pypdfium2`），不用 AGPL 的 PyMuPDF。
