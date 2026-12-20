---
"ownsand-agent": patch
---

On Windows, the service launcher now reports an unconfirmed payload exit when its wait for the payload fails after it terminated the payload job. The returned failure keeps the earlier stop error and adds the wait error. Before, it treated the failed wait as an observed exit and dropped the wait error. A prompt exit, a failed read of the exit code of an exited payload and the job cleanup keep their behavior.
