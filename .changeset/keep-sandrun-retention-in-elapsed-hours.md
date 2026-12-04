---
"sandrun-api": patch
---

Delete audit events and ended requests and runners at a cutoff of 2160 and 720 elapsed hours. The cutoff no longer shifts by an hour when the database session time zone has a daylight-saving transition.
