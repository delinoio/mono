---
"delino-gateway": patch
---

The TOML editor of `setup` now reads a whole table when the last line of a multi-line string in it starts with `#`. Before, it treated that line as a comment and cut the table short.
