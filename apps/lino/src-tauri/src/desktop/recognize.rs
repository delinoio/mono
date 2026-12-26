// SPDX-License-Identifier: Apache-2.0

/// Process only bytes that the user explicitly selected for local recognition.
/// The desktop frontend omits the action on unsupported platforms.
#[tauri::command]
pub async fn lino_recognize(content_base64: String, mime: String) -> Result<String, &'static str> {
    #[cfg(target_os = "macos")]
    {
        static ACTIVE: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(1);
        let permit = ACTIVE.try_acquire().map_err(|_| "busy")?;
        tokio::task::spawn_blocking(move || {
            let _guard = permit;
            recognize(content_base64, &mime)
        })
        .await
        .map_err(|_| "unavailable")?
    }
    #[cfg(windows)]
    {
        let _ = (content_base64, mime);
        Err("unsupported")
    }
}

#[cfg(target_os = "macos")]
fn recognize(content_base64: String, mime: &str) -> Result<String, &'static str> {
    use base64::{Engine, engine::general_purpose::STANDARD};

    const MAX_FILE: usize = 16 << 20;
    if content_base64.len() > MAX_FILE.div_ceil(3) * 4 {
        return Err("invalid_request");
    }
    let bytes = STANDARD
        .decode(content_base64)
        .map_err(|_| "invalid_request")?;
    if bytes.len() > MAX_FILE {
        return Err("invalid_request");
    }
    let pdf = match mime {
        "image/png" if bytes.starts_with(b"\x89PNG\r\n\x1a\n") => false,
        "image/jpeg" if bytes.starts_with(b"\xff\xd8\xff") => false,
        "application/pdf" if bytes.starts_with(b"%PDF-") => true,
        _ => return Err("invalid_request"),
    };
    unsafe extern "C" {
        fn lino_extract_text(
            bytes: *const u8,
            len: usize,
            pdf: bool,
            out: *mut u8,
            capacity: usize,
        ) -> usize;
    }
    let mut buf = [0u8; 8192];
    // SAFETY: both slices remain live throughout the synchronous call.
    // The adapter copies input, writes at most capacity and retains no pointer.
    let len = unsafe {
        lino_extract_text(
            bytes.as_ptr(),
            bytes.len(),
            pdf,
            buf.as_mut_ptr(),
            buf.len(),
        )
    };
    let text = std::str::from_utf8(buf.get(..len).ok_or("unavailable")?)
        .map_err(|_| "unavailable")?
        .trim();
    if text.is_empty() || text.contains('\0') {
        return Err("unavailable");
    }
    Ok(text.to_owned())
}

#[cfg(all(test, target_os = "macos"))]
mod tests {
    use base64::{Engine, engine::general_purpose::STANDARD};

    use super::recognize;

    #[test]
    fn rejects_wrong_formats_and_broken_documents() {
        for (data, mime) in [
            ("base64?", "image/png"),
            ("SGk=", "application/pdf"),
            ("SGk=", "text/html"),
        ] {
            assert_eq!(recognize(data.into(), mime), Err("invalid_request"));
        }
        assert_eq!(
            recognize(STANDARD.encode(b"%PDF-1.4\n"), "application/pdf"),
            Err("unavailable")
        );
    }
}
