use derby_wire::poo;

const FIXTURE: &str =
    include_str!("../../../../bridge/internal/harness/testdata/agy/translated.json");

#[test]
fn agy_translated_fixture_decodes() {
    let document: serde_json::Value =
        serde_json::from_str(FIXTURE).expect("translated fixture is valid JSON");
    let fixtures = document["fixtures"]
        .as_array()
        .expect("translated fixture has fixtures");
    assert_eq!(fixtures.len(), 2);
    let mut event_count = 0usize;
    let mut history_count = 0usize;
    for fixture in fixtures {
        let name = fixture["name"].as_str().expect("fixture has a name");
        let events = fixture["events"]
            .as_array()
            .unwrap_or_else(|| panic!("{name}: events is an array"));
        let history = fixture["history"]
            .as_array()
            .unwrap_or_else(|| panic!("{name}: history is an array"));
        assert!(!events.is_empty(), "{name}: events is not empty");
        assert!(!history.is_empty(), "{name}: history is not empty");
        for (index, event) in events.iter().enumerate() {
            let _: poo::Event = serde_json::from_value(event.clone())
                .unwrap_or_else(|error| panic!("{name} event {index}: {error}"));
            event_count += 1;
        }
        for (index, item) in history.iter().enumerate() {
            let decoded: poo::HistoryItem = serde_json::from_value(item.clone())
                .unwrap_or_else(|error| panic!("{name} history {index}: {error}"));
            assert!(decoded.seq > 0, "{name} history {index}: seq is positive");
            assert!(
                !decoded.type_.is_empty(),
                "{name} history {index}: type is present"
            );
            history_count += 1;
        }
    }
    assert!(event_count > 0);
    assert!(history_count > 0);
}
