---
"sandrun-cli": patch
---

Align `sandrun` text table columns for emoji sequences (skin tones and emoji presentation selectors) and decomposed Hangul syllables, so the next column starts at the same display cell as for their single-character equivalents. A zero-width joiner is escaped as the visible text `\u200d` before measuring, so a cell with one, such as a family emoji, is measured as that escape text and the next column is padded after the emitted width.
