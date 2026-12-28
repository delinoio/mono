// SPDX-License-Identifier: Apache-2.0
use super::*;

const MOBILE: &str = "io.delino.lino://login/callback";

#[test]
fn only_the_matching_mobile_callback_can_end_sign_in() {
    let parse = |url: &str| callback(&Url::parse(url).unwrap(), MOBILE, "current");
    for url in [
        "io.delino.delidev://login/callback?state=current&code=a",
        "io.delino.lino://other/callback?state=current&code=a",
        "io.delino.lino://login/wrong?state=current&code=a",
        "io.delino.lino://login/callback?state=previous&code=a",
        "io.delino.lino://login/callback?state=current&state=x&code=a",
        "io.delino.lino://login/callback?state=current&code=a&code=b",
        "io.delino.lino://login/callback?state=current&code=a&error=access_denied",
        "io.delino.lino://login/callback?state=current&code=",
        "io.delino.lino://login/callback?state=current&code=a#fragment",
        "io.delino.lino://login/callback?error=access_denied",
    ] {
        assert!(parse(url).is_none());
    }
    assert_eq!(
        parse(&format!("{MOBILE}?state=current&error=access_denied")),
        Some(Err(Error::Denied))
    );
    assert_eq!(
        parse(&format!("{MOBILE}?state=current&code=a%2Bb"))
            .unwrap()
            .unwrap()
            .as_str(),
        "a+b"
    );
}

#[test]
fn exchange_uses_the_original_redirect_and_the_verifier_for_the_s256_challenge() {
    let client = Client {
        tenant: &Url::parse("https://tenant.example").unwrap(),
        client_id: "native",
        mobile_redirect: MOBILE,
        scope: "openid offline_access",
        resources: &["https://api.example"],
    };
    let grant = Authorization {
        id: Uuid::now_v7(),
        redirect: MOBILE.into(),
        code: Secret::new("code".into()),
        verifier: Secret::new(random().unwrap()),
    };
    let url = client.url(MOBILE, "one-time", &grant.verifier).unwrap();
    let query = url
        .query_pairs()
        .collect::<std::collections::HashMap<_, _>>();
    let fields = grant
        .fields(&client)
        .into_iter()
        .collect::<std::collections::HashMap<_, _>>();
    assert_eq!(query["redirect_uri"], fields["redirect_uri"]);
    assert_eq!(query["client_id"], fields["client_id"]);
    assert_eq!(query["state"], "one-time");
    assert_eq!(query["code_challenge_method"], "S256");
    assert!(!url.as_str().contains(fields["code_verifier"]));
    assert_eq!(fields["code_verifier"].len(), 43);
    assert_eq!(
        query["code_challenge"],
        URL_SAFE_NO_PAD.encode(Sha256::digest(fields["code_verifier"]))
    );
}

#[test]
fn a_late_exchange_cannot_replace_a_new_session_or_undo_sign_out() {
    let login = Login::default();
    let id = Uuid::now_v7();
    let grant = || Authorization {
        id,
        redirect: MOBILE.into(),
        code: Secret::default(),
        verifier: Secret::default(),
    };
    login.current.send_replace(Some(id));
    login.cancel();
    assert_eq!(login.finish(grant()), Err(Error::Canceled));
    login.current.send_replace(Some(Uuid::now_v7()));
    assert_eq!(login.finish(grant()), Err(Error::Canceled));
    login.current.send_replace(Some(id));
    assert_eq!(login.finish(grant()), Ok(id));
    assert_eq!(login.finish(grant()), Err(Error::Canceled));
}

#[cfg(not(any(target_os = "ios", target_os = "android")))]
#[tokio::test]
async fn loopback_ignores_unrelated_requests_and_closes_after_a_match() {
    use tokio::{
        io::{AsyncReadExt, AsyncWriteExt},
        net::TcpStream,
    };
    let (listener, redirect) = loopback::bind().await.unwrap();
    let address = listener.local_addr().unwrap();
    assert!(address.ip().is_loopback());
    let receive =
        tokio::spawn(async move { loopback::receive(listener, &redirect, "current").await });
    for (host, path, status) in [
        (
            "other".to_owned(),
            "/callback?state=current&code=bad",
            "400",
        ),
        (address.to_string(), "/callback?state=stale&code=bad", "400"),
        (
            address.to_string(),
            "/callback?state=current&code=returned",
            "200",
        ),
    ] {
        let mut connection = TcpStream::connect(address).await.unwrap();
        connection
            .write_all(format!("GET {path} HTTP/1.1\r\nHost: {host}\r\n\r\n").as_bytes())
            .await
            .unwrap();
        let mut response = String::new();
        connection.read_to_string(&mut response).await.unwrap();
        assert!(response.starts_with(&format!("HTTP/1.1 {status}")));
        assert!(!response.contains("returned"));
    }
    assert_eq!(receive.await.unwrap().unwrap().as_str(), "returned");
    assert!(TcpStream::connect(address).await.is_err());
}

#[cfg(not(any(target_os = "ios", target_os = "android")))]
#[tokio::test]
async fn cancel_wakes_the_waiter_and_closes_the_listener() {
    let login = Login::default();
    let client = Client {
        tenant: &Url::parse("https://tenant.example").unwrap(),
        client_id: "native",
        mobile_redirect: MOBILE,
        scope: "openid offline_access",
        resources: &["https://api.example"],
    };
    let (send, receive) = tokio::sync::oneshot::channel();
    let sign_in = login.authorize(&client, |url| {
        let redirect = url
            .query_pairs()
            .find(|(k, _)| k == "redirect_uri")
            .unwrap()
            .1;
        send.send(Url::parse(&redirect).unwrap()).unwrap();
        Ok(())
    });
    let cancel = async {
        let redirect = receive.await.unwrap();
        login.cancel();
        redirect
    };
    let (result, redirect) = tokio::time::timeout(Duration::from_secs(3), async {
        tokio::join!(sign_in, cancel)
    })
    .await
    .unwrap();
    assert!(matches!(result, Err(Error::Canceled)));
    assert!(
        tokio::net::TcpStream::connect(("127.0.0.1", redirect.port().unwrap()))
            .await
            .is_err()
    );
}
