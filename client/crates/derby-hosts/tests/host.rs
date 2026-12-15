use derby_hosts::{HostDescriptor, HostId, HostKind, local_endpoint, parse_local_endpoint};
use std::path::Path;

#[test]
fn ids_validate_on_input_and_decode() {
    for value in ["a", "A-Z_09", &"a".repeat(64)] {
        let id: HostId = value.parse().unwrap();
        assert_eq!(id.to_string(), value);
        assert_eq!(serde_json::to_value(id).unwrap(), value);
    }
    for value in ["", " a", "é", "a/b", "a.b", &"a".repeat(65)] {
        assert!(HostId::new(value).is_err());
        assert!(serde_json::from_value::<HostId>(value.into()).is_err());
    }
}

#[test]
fn local_paths_are_literal_and_clean() {
    let socket = Path::new("/tmp/a b/%20");
    let host = HostDescriptor::local(HostId::local(), "This computer", socket).unwrap();
    assert_eq!(host.endpoint, "unix:/tmp/a b/%20");
    assert_eq!(parse_local_endpoint(&host.endpoint).unwrap(), socket);
    assert_eq!(host.kind, HostKind::Local);
    for path in [
        "", "/", "file", "//tmp/s", "/tmp/", "/tmp/./s", "/../s", "/tmp//s", "/s#1", "/s?", "/s\n",
    ] {
        assert!(local_endpoint(Path::new(path)).is_err(), "{path:?}");
        assert!(parse_local_endpoint(&format!("unix:{path}")).is_err());
    }
    for other in ["/s", "UNIX:/s", "http://host/s"] {
        assert!(parse_local_endpoint(other).is_err());
    }
}

#[test]
fn remote_requires_secure_url_without_credentials_or_fragment() {
    let remote = |url: &str| HostDescriptor::remote(HostId::new("a").unwrap(), "A", url, None);
    for url in [
        "wss://server/ws",
        "wss://127.0.0.1:789/ws?x=y",
        "wss://[::1]",
    ] {
        assert!(remote(url).is_ok());
    }
    for url in [
        "unix:/tmp/s",
        "wss:",
        "ws://localhost",
        "wss:///ws",
        "https://host",
        "wss://x:bad",
        "wss://user@host",
        "wss://:pass@host",
        "wss://host/ws#",
        "wss://ho\nst",
    ] {
        assert!(remote(url).is_err(), "{url:?}");
    }
}

#[test]
fn labels_are_bounded_by_characters_and_round_trip() {
    let remote = |name: &str, identity: &str| {
        HostDescriptor::remote(
            HostId::new("a").unwrap(),
            name,
            "wss://server/ws",
            Some(identity.to_owned()),
        )
    };
    let host = remote(&"é".repeat(80), &"x".repeat(128)).unwrap();
    let json = serde_json::to_value(&host).unwrap();
    assert_eq!(json["kind"], "remote");
    assert_eq!(
        serde_json::from_value::<HostDescriptor>(json).unwrap(),
        host
    );
    for invalid in ["", "   ", "a\tb", "\nx", &"x".repeat(129)] {
        assert!(remote(invalid, "id").is_err());
        assert!(remote("A", invalid).is_err());
    }
    assert!(remote(&"é".repeat(81), "id").is_err());
}
