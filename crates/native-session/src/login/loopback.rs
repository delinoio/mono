// SPDX-License-Identifier: Apache-2.0
use std::{net::Ipv4Addr, time::Duration};

use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::{TcpListener, TcpStream},
    time::timeout,
};

use super::{Error, Secret, Url, callback};

pub(super) async fn bind() -> Result<(TcpListener, String), Error> {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))
        .await
        .map_err(|error| {
            tracing::warn!(kind = ?error.kind(), "login_bind_failed");
            Error::Failed
        })?;
    let address = listener.local_addr().map_err(|_| Error::Failed)?;
    Ok((listener, format!("http://{address}/callback")))
}

pub(super) async fn receive(
    listener: TcpListener,
    redirect: &str,
    state: &str,
) -> Result<Secret, Error> {
    let host = listener
        .local_addr()
        .map_err(|_| Error::Failed)?
        .to_string();
    loop {
        let (mut stream, _) = listener.accept().await.map_err(|_| Error::Failed)?;
        // A browser can open a speculative connection without sending a
        // request.
        let result = timeout(Duration::from_secs(2), request(&mut stream, &host))
            .await
            .ok()
            .flatten()
            .and_then(|url| callback(&url, redirect, state));
        let response = if result.is_some() {
            "HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nCache-Control: \
             no-store\r\nReferrer-Policy: no-referrer\r\nConnection: close\r\n\r\n<!doctype \
             html><script>history.replaceState(null,'','/');window.close()</script>"
        } else {
            "HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
        };
        let _ = timeout(
            Duration::from_secs(1),
            stream.write_all(response.as_bytes()),
        )
        .await;
        if let Some(result) = result {
            return result;
        }
    }
}

async fn request(stream: &mut TcpStream, host: &str) -> Option<Url> {
    let mut buffer = vec![0; 16384];
    let mut used = 0;
    loop {
        let count = stream.read(&mut buffer[used..]).await.ok()?;
        if count == 0 {
            return None;
        }
        used += count;
        let mut headers = [httparse::EMPTY_HEADER; 64];
        let mut request = httparse::Request::new(&mut headers);
        if request.parse(&buffer[..used]).ok()?.is_partial() {
            continue;
        }
        let mut hosts = request
            .headers
            .iter()
            .filter(|h| h.name.eq_ignore_ascii_case("host"));
        if request.method != Some("GET")
            || hosts.next()?.value != host.as_bytes()
            || hosts.next().is_some()
        {
            return None;
        }
        let path = request.path?;
        if !path.starts_with("/callback?") {
            return None;
        }
        return Url::parse(&format!("http://{host}{path}")).ok();
    }
}
