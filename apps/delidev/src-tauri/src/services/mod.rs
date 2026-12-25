// SPDX-License-Identifier: Apache-2.0

//! One module for each service API.
//!
//! Text in the results comes from a service and is untrusted data.

pub mod cloudflare;
pub mod firebase;
pub mod grafana;
pub mod issues;
pub mod posthog;
pub mod registration;
pub mod search_console;
pub mod supabase;

use serde::{Deserialize, Deserializer, Serialize};
use url::Url;

/// One page of a list.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Page<T> {
    pub items: Vec<T>,
    /// `null` on the last page.
    pub next_page: Option<u32>,
}

/// Accepts a number, or a string that contains one. Some services send counts
/// as strings.
fn lenient_count<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Option<u64>, D::Error> {
    #[derive(Deserialize)]
    #[serde(untagged)]
    enum Count {
        Number(u64),
        Text(String),
    }

    Ok(match Option::<Count>::deserialize(deserializer)? {
        Some(Count::Number(number)) => Some(number),
        Some(Count::Text(text)) => text.parse().ok(),
        None => None,
    })
}

/// Keeps a link from a service only when a browser can open it safely.
fn web_url(value: Option<String>) -> Option<String> {
    value.filter(|text| Url::parse(text).is_ok_and(|url| matches!(url.scheme(), "https" | "http")))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn web_url_rejects_other_schemes() {
        let filter = |text: &str| web_url(Some(text.to_owned()));

        assert!(filter("https://example.test/a").is_some());
        assert!(filter("javascript:alert(1)").is_none());
        assert!(filter("/relative").is_none());
    }
}
