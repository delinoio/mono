---
"ownsand-agent": patch
---

`ownsand-agent reset --yes` with the Firecracker runtime now deletes the host tap devices and the nftables table only after it confirms that every recorded VM process has stopped. Before, the network clean-up ran first, so a reset that kept the local data because it could not verify or stop a VM had already removed the network of a VM that might still run. An absent state directory, a damaged layout without launch records and a verified stop still run the clean-up, and a failed clean-up still makes reset exit with status 1 after the local deletion.
