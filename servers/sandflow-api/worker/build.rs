// SPDX-License-Identifier: FSL-1.1-ALv2

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let root = "../../../protos";
    for service in ["accounts", "sandflow", "sandrun", "sandcrew", "ownsand"] {
        println!("cargo:rerun-if-changed={root}/delino/{service}/v1");
    }
    let descriptors = protox::compile(
        [
            "delino/accounts/v1/organization.proto",
            "delino/accounts/v1/usage.proto",
            "delino/sandflow/v1/sandflow.proto",
            "delino/sandrun/v1/dev_session.proto",
            "delino/sandcrew/v1/session.proto",
            "delino/ownsand/v1/common.proto",
            "delino/ownsand/v1/device.proto",
            "delino/ownsand/v1/sandbox.proto",
            "delino/ownsand/v1/snapshot.proto",
            "delino/ownsand/v1/data_path.proto",
            "delino/ownsand/v1/relay.proto",
            "delino/ownsand/v1/data_frame.proto",
            "delino/ownsand/v1/warm_pool.proto",
        ],
        [root],
    )?;
    prost_build::Config::new().compile_fds(descriptors)?;
    Ok(())
}
