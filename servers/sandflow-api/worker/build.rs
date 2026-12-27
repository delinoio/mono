// SPDX-License-Identifier: FSL-1.1-ALv2

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let root = "../../../protos";
    for service in ["sandflow", "sandrun", "sandcrew"] {
        println!("cargo:rerun-if-changed={root}/delino/{service}/v1");
    }
    let descriptors = protox::compile(
        [
            "delino/sandflow/v1/sandflow.proto",
            "delino/sandrun/v1/dev_session.proto",
            "delino/sandcrew/v1/session.proto",
        ],
        [root],
    )?;
    prost_build::Config::new().compile_fds(descriptors)?;
    Ok(())
}
