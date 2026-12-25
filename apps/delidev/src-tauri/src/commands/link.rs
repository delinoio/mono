// SPDX-License-Identifier: Apache-2.0

use tauri::{AppHandle, State};
use tauri_plugin_opener::OpenerExt;
use url::Url;

use super::Result;
use crate::{
    core::Core,
    error::{CommandError, ErrorCode, Field},
    operation::Operation,
};

/// Opens a page of a service in the system browser.
///
/// The URL can come from a service, so it is untrusted. The app gives the
/// operating system only addresses of web pages, because other schemes can
/// start a local program.
#[tauri::command]
pub async fn link_open(app: AppHandle, core: State<'_, Core>, url: String) -> Result<()> {
    core.local(Operation::LinkOpen, None, None, move |_| {
        let page = web_page(&url)?;
        app.opener()
            .open_url(page, None::<&str>)
            .map_err(|_| ErrorCode::BrowserUnavailable.into())
    })
    .await
}

fn web_page(value: &str) -> Result<Url> {
    Url::parse(value)
        .ok()
        .filter(|url| matches!(url.scheme(), "https" | "http"))
        .filter(|url| url.username().is_empty() && url.password().is_none())
        .ok_or(CommandError::invalid(Field::Resource))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn opens_only_web_pages() {
        for url in ["https://example.test/a?b=c#d", "http://192.168.0.12:3000/"] {
            assert_eq!(web_page(url).unwrap().as_str(), url);
        }
        for url in [
            "file:///etc/passwd",
            "javascript:alert(1)",
            "ms-settings:privacy",
            "https://user:secret@example.test/",
            "https://user@example.test/",
            "/relative",
            "",
        ] {
            assert_eq!(
                web_page(url).unwrap_err(),
                CommandError::invalid(Field::Resource),
                "{url}"
            );
        }
    }
}
