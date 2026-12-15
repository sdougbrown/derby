use derby_hosts::{HostDescriptor, HostError, HostId, Places, PlacesStore};
use serde_json::json;
use std::{fs, path::Path};

fn local() -> HostDescriptor {
    HostDescriptor::local(HostId::local(), "Home", Path::new("/tmp/s")).unwrap()
}

#[test]
fn edits_preserve_order_and_active_host() {
    let mut places = Places::new();
    let mut a = HostDescriptor::remote(
        HostId::new("a").unwrap(),
        "A",
        "wss://server/ws",
        Some("me".into()),
    )
    .unwrap();
    places.upsert(a.clone()).unwrap();
    places.set_active(Some(&a.id)).unwrap();
    assert!(places.set_active(Some(&HostId::local())).is_err());
    places.upsert(local()).unwrap();
    a.name = "B".into();
    places.upsert(a.clone()).unwrap();
    let invalid = HostDescriptor {
        name: "".into(),
        ..a.clone()
    };
    assert!(places.upsert(invalid).is_err());
    assert_eq!(places.hosts(), &[a.clone(), local()]);
    assert_eq!(places.local(), Some(&local()));
    assert!(places.remove(&HostId::local()));
    assert!(!places.remove(&HostId::local()));
    assert_eq!(places.active(), Some(&a.id));
    assert!(places.remove(&a.id));
    assert_eq!(places.active(), None);
}

#[test]
fn missing_then_round_trip_with_atomic_private_replacement() {
    let dir = tempfile::tempdir().unwrap();
    let store = PlacesStore::new(dir.path().join("nested/derby/places.json"));
    assert!(!store.exists());
    let mut places = store.load().unwrap();
    assert_eq!(places, Places::default());
    places.upsert(local()).unwrap();
    places.set_active(Some(&HostId::local())).unwrap();
    store.save(&places).unwrap();
    assert!(store.exists());
    assert_eq!(store.load().unwrap(), places);
    let first = fs::read(store.path()).unwrap();
    assert_eq!(
        serde_json::from_slice::<serde_json::Value>(&first).unwrap(),
        json!({"version":1,"active":"local","hosts":[{"id":"local","name":"Home","kind":"local","endpoint":"unix:/tmp/s"}]})
    );
    let previous = dir.path().join("previous");
    fs::hard_link(store.path(), &previous).unwrap();
    places.set_active(None).unwrap();
    store.save(&places).unwrap();
    assert_eq!(fs::read(previous).unwrap(), first);
    assert_eq!(store.load().unwrap(), places);
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = |p: &Path| fs::metadata(p).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode(store.path()), 0o600);
        assert_eq!(mode(store.path().parent().unwrap()), 0o700);
    }
}

#[test]
fn corrupt_is_not_missing() {
    let dir = tempfile::tempdir().unwrap();
    let store = PlacesStore::new(dir.path().join("places.json"));
    for raw in [
        "{",
        "[1,null,[]]",
        r#"{"version":1,"hosts":[["local","local","Home","unix:/s",null]]}"#,
        r#"{"version":1}"#,
        r#"{"version":1,"hosts":[],"unknown":false}"#,
        r#"{"version":1,"hosts":[{"id":"local","name":"Home","kind":"local","endpoint":"unix:/s","extra":null}]}"#,
    ] {
        fs::write(store.path(), raw).unwrap();
        assert!(matches!(store.load(), Err(HostError::PlacesCorrupt)));
    }
    let load = |data: serde_json::Value| {
        fs::write(store.path(), data.to_string()).unwrap();
        store.load()
    };
    assert!(matches!(
        load(json!({"version":2,"hosts":[]})),
        Err(HostError::PlacesVersion(2))
    ));
    assert!(matches!(
        load(json!({"version":1,"hosts":[local(), local()]})),
        Err(HostError::DuplicateId)
    ));
    assert!(matches!(
        load(json!({"version":1,"hosts":[],"active":"absent"})),
        Err(HostError::UnknownHost)
    ));
    let mut invalid = local();
    invalid.endpoint = "unix:relative".into();
    assert!(matches!(
        load(json!({"version":1,"hosts":[invalid]})),
        Err(HostError::InvalidLocalEndpoint)
    ));
    assert_eq!(store.load_or_default(), Places::default());
    assert!(matches!(
        PlacesStore::new(dir.path()).load(),
        Err(HostError::PlacesIo(_))
    ));
}
