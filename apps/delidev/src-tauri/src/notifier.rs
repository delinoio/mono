// SPDX-License-Identifier: Apache-2.0

//! Local notifications.

use tauri::{AppHandle, Runtime};
use tauri_plugin_notification::NotificationExt;

/// The text of a notification. Both parts can contain untrusted text.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LocalNotification {
    pub title: String,
    pub body: String,
}

/// The operating system did not accept a notification.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct NotShown;

pub trait Notifier: Send + Sync {
    fn show(&self, notification: LocalNotification) -> Result<(), NotShown>;
}

/// Shows notifications with the operating system.
pub struct SystemNotifier<R: Runtime>(pub AppHandle<R>);

impl<R: Runtime> Notifier for SystemNotifier<R> {
    fn show(&self, notification: LocalNotification) -> Result<(), NotShown> {
        self.0
            .notification()
            .builder()
            .title(notification.title)
            .body(plain_body(notification.body))
            .show()
            .map_err(|_| NotShown)
    }
}

/// Notification servers on Linux read the body as markup, so a service could
/// add a link or change the form of the text. The title has no markup.
///
/// <https://specifications.freedesktop.org/notification/latest/markup.html>
fn plain_body(body: String) -> String {
    if cfg!(target_os = "linux") {
        body.replace('&', "&amp;")
            .replace('<', "&lt;")
            .replace('>', "&gt;")
    } else {
        body
    }
}

#[cfg(test)]
pub mod testing {
    use std::sync::Mutex;

    use super::*;

    /// Collects notifications.
    #[derive(Default)]
    pub struct MemoryNotifier {
        pub shown: Mutex<Vec<LocalNotification>>,
        pub fails: Mutex<bool>,
    }

    impl MemoryNotifier {
        /// Returns the titles and removes the notifications.
        pub fn take(&self) -> Vec<(String, String)> {
            std::mem::take(&mut *self.shown.lock().unwrap())
                .into_iter()
                .map(|shown| (shown.title, shown.body))
                .collect()
        }
    }

    impl Notifier for MemoryNotifier {
        fn show(&self, notification: LocalNotification) -> Result<(), NotShown> {
            if *self.fails.lock().unwrap() {
                return Err(NotShown);
            }
            self.shown.lock().unwrap().push(notification);
            Ok(())
        }
    }
}

// Only Linux reads markup in the text of a notification.
#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;

    #[test]
    fn a_body_contains_no_markup() {
        assert_eq!(
            plain_body("<a href=\"x\">a & b</a>".to_owned()),
            "&lt;a href=\"x\"&gt;a &amp; b&lt;/a&gt;"
        );
    }
}
