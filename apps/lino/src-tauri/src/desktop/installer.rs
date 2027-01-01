// SPDX-License-Identifier: Apache-2.0
//! Fetch only the current signed package for this host. The service owns
//! updates.
use std::{io::Write, time::Duration};

use base64::{
    Engine,
    engine::general_purpose::{STANDARD, STANDARD_NO_PAD},
};
use reqwest::Client;
use ring::{
    digest::{SHA256, digest},
    signature::{ED25519, UnparsedPublicKey},
};
use semver::Version;
use serde::Deserialize;

use super::{auth::read_bytes, platform};

const FAILED: &str = "install_failed";
const MANIFEST: &str = "https://releases.delino.io/ownsand-agent/manifest.json";
const KEY: &str = "noI2kKbgHxh3ayBRHhQ5f+UL3NW0gxvbgbT+ew/1/+I=";
type Result<T> = std::result::Result<T, &'static str>;

#[derive(Deserialize)]
struct Manifest {
    schema: u32,
    sequence: u64,
    releases: Vec<Release>,
    revoked_versions: Option<Vec<String>>,
}
#[derive(Deserialize)]
struct Release {
    version: String,
    default: bool,
    #[serde(default)]
    installers: Vec<Package>,
}
#[derive(Deserialize)]
struct Package {
    platform: String,
    url: url::Url,
    sha256: String,
}

fn version(text: &str) -> Result<Version> {
    Version::parse(text.strip_prefix('v').unwrap_or(text))
        .ok()
        .filter(|v| v.build.is_empty())
        .ok_or(FAILED)
}

pub fn compatible(text: &str) -> bool {
    version(text).is_ok_and(|v| v >= Version::new(0, 3, 4))
}

fn select(manifest: &[u8], signature: &[u8], key: &[u8], platform: &str) -> Result<Package> {
    let encoded = std::str::from_utf8(signature).map_err(|_| FAILED)?.trim();
    let signature = STANDARD
        .decode(encoded)
        .or_else(|_| STANDARD_NO_PAD.decode(encoded))
        .map_err(|_| FAILED)?;
    UnparsedPublicKey::new(&ED25519, key)
        .verify(manifest, &signature)
        .map_err(|_| FAILED)?;
    let manifest: Manifest = serde_json::from_slice(manifest).map_err(|_| FAILED)?;
    if manifest.schema != 1 || manifest.sequence == 0 {
        return Err(FAILED);
    }
    let revoked = manifest
        .revoked_versions
        .unwrap_or_default()
        .iter()
        .map(|s| version(s))
        .collect::<Result<Vec<_>>>()?;
    let mut matched = None;
    for release in manifest.releases.into_iter().filter(|r| r.default) {
        if !compatible(&release.version) || revoked.contains(&version(&release.version)?) {
            continue;
        }
        for p in release
            .installers
            .into_iter()
            .filter(|p| p.platform == platform)
        {
            if p.url.scheme() != "https"
                || !p.url.username().is_empty()
                || p.url.password().is_some()
                || matched.is_some()
            {
                return Err(FAILED);
            }
            matched = Some(p);
        }
    }
    matched.ok_or(FAILED)
}

async fn get(client: &Client, url: &str, limit: usize) -> Result<Vec<u8>> {
    let response = client.get(url).send().await.map_err(|_| "unavailable")?;
    if response.status() != reqwest::StatusCode::OK {
        return Err(FAILED);
    }
    read_bytes(response, limit).await
}

async fn package(platform: &str) -> Result<Vec<u8>> {
    // Release assets redirect to short-lived HTTPS URLs. The installer client
    // never carries an API credential or cookies.
    let client = Client::builder()
        .https_only(true)
        .referer(false)
        .timeout(Duration::from_secs(300))
        .connect_timeout(Duration::from_secs(10))
        .build()
        .map_err(|_| FAILED)?;
    let data = get(&client, MANIFEST, 1 << 20).await?;
    let sig = get(&client, &format!("{MANIFEST}.sig"), 4096).await?;
    let package = select(
        &data,
        &sig,
        &STANDARD.decode(KEY).map_err(|_| FAILED)?,
        platform,
    )?;
    let bytes = get(&client, package.url.as_str(), 256 << 20).await?;
    let hash = digest(&SHA256, &bytes)
        .as_ref()
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect::<String>();
    if hash != package.sha256 {
        return Err(FAILED);
    }
    Ok(bytes)
}

pub async fn run(remove: bool) -> Result<()> {
    #[cfg(target_os = "macos")]
    if remove {
        return outcome(
            tokio::task::spawn_blocking(platform::remove)
                .await
                .map_err(|_| FAILED)?,
        );
    }
    #[cfg(windows)]
    let platform = if remove {
        platform::removal_platform()
    } else {
        platform::platform()
    }
    .ok_or("unsupported")?;
    #[cfg(target_os = "macos")]
    let platform = platform::platform().ok_or("unsupported")?;
    let bytes = package(platform).await?;
    let result = tokio::task::spawn_blocking(move || {
        let dir = tempfile::tempdir()?;
        let path = dir.path().join(platform::PACKAGE);
        {
            let mut file = std::fs::File::create_new(&path)?;
            file.write_all(&bytes)?;
            file.sync_all()?;
        }
        #[cfg(target_os = "macos")]
        return platform::install(&path);
        #[cfg(windows)]
        return platform::install(&path, remove);
    })
    .await
    .map_err(|_| FAILED)?;
    outcome(result)
}

fn outcome(result: std::io::Result<bool>) -> Result<()> {
    match result {
        Ok(true) => Ok(()),
        Ok(false) => Err("install_canceled"),
        Err(_) => Err(FAILED),
    }
}

#[cfg(test)]
mod tests {
    use ring::signature::{Ed25519KeyPair, KeyPair};
    use serde_json::json;

    use super::*;

    #[test]
    fn only_a_signed_default_nonrevoked_installer_can_run() {
        let pair = Ed25519KeyPair::from_seed_unchecked(&[9; 32]).unwrap();
        let public = pair.public_key().as_ref();
        let mut value = json!({"schema":1,"sequence":1,"releases":[
            {"version":"0.3.4","default":true,"artifacts":[{"platform":"windows-arm64"}],
            "installers":[{"platform":"darwin-arm64","url":"https://example.com/setup.pkg","sha256":"abc"}]}
        ]});
        let data = serde_json::to_vec(&value).unwrap();
        let sig = STANDARD.encode(pair.sign(&data).as_ref());
        assert!(select(&data, sig.as_bytes(), public, "darwin-arm64").is_ok());
        assert!(select(&data, sig.as_bytes(), public, "windows-arm64").is_err());
        value["revoked_versions"] = json!(["v0.3.4"]);
        let changed = serde_json::to_vec(&value).unwrap();
        assert!(select(&changed, sig.as_bytes(), public, "darwin-arm64").is_err());
        let signed = STANDARD.encode(pair.sign(&changed).as_ref());
        assert!(select(&changed, signed.as_bytes(), public, "darwin-arm64").is_err());
        assert!(!compatible("0.3.3"));
        assert!(!compatible("0.3.4-preview"));
        assert!(compatible("v0.4.0"));
    }
}
