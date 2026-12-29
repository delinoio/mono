// SPDX-License-Identifier: Apache-2.0
use tauri::{App, Context, Runtime, WebviewWindowBuilder};
use url::Url;

const LABEL: &str = "main";
#[cfg(target_os = "macos")]
const BUNDLED_ORIGIN: &str = "tauri://localhost";
#[cfg(any(windows, target_os = "linux"))]
const BUNDLED_ORIGIN: &str = "http://tauri.localhost";

pub(crate) fn defer_creation<R: Runtime>(mut context: Context<R>) -> Context<R> {
    // Attach the navigation handler before Tauri loads the first page.
    context
        .config_mut()
        .app
        .windows
        .iter_mut()
        .find(|window| window.label == LABEL)
        .expect("missing Lino main window configuration")
        .create = false;
    context
}

pub(crate) fn create<R: Runtime>(app: &App<R>) -> tauri::Result<()> {
    let config = app.config();
    let window = config
        .app
        .windows
        .iter()
        .find(|window| window.label == LABEL)
        .expect("missing Lino main window configuration");
    let bundled = Url::parse(BUNDLED_ORIGIN).expect("valid Lino bundled origin");
    let dev_url = config.build.dev_url.clone();
    WebviewWindowBuilder::from_config(app, window)?
        .on_navigation(move |url| {
            let allowed = allows_navigation(url, &bundled, dev_url.as_ref());
            if !allowed {
                tracing::warn!("lino_main_navigation_blocked");
            }
            allowed
        })
        .build()?;
    Ok(())
}

fn allows_navigation(url: &Url, bundled: &Url, dev_url: Option<&Url>) -> bool {
    if !url.username().is_empty() || url.password().is_some() {
        return false;
    }

    let matches_origin = |origin: &Url| {
        url.scheme() == origin.scheme()
            && url.host_str() == origin.host_str()
            && url.port() == origin.port()
    };
    matches_origin(bundled)
        || (cfg!(debug_assertions)
            && tauri::is_dev()
            && dev_url
                .is_some_and(|dev| matches!(dev.scheme(), "http" | "https") && matches_origin(dev)))
}

#[cfg(test)]
mod tests;
