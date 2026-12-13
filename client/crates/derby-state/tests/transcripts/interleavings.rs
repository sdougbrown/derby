use super::*;

fn permute<const N: usize>(mut test: impl FnMut([usize; N])) -> usize {
    fn visit<const N: usize>(
        order: &mut [usize; N],
        i: usize,
        test: &mut impl FnMut([usize; N]),
    ) -> usize {
        if i == N {
            test(*order);
            return 1;
        }
        (i..N)
            .map(|j| {
                order.swap(i, j);
                let count = visit(order, i + 1, test);
                order.swap(i, j);
                count
            })
            .sum()
    }
    visit(&mut std::array::from_fn::<_, N, _>(|i| i), 0, &mut test)
}

struct Race {
    client: Client,
    pending: HashMap<RequestId, (Method, String, Option<i64>)>,
}

impl Race {
    fn new(client: Client) -> Self {
        Self {
            client,
            pending: HashMap::new(),
        }
    }

    fn send(&mut self, method: Method, params: Value) -> RequestId {
        let session = params["session_id"].as_str().unwrap_or_default();
        let opening = self
            .client
            .store
            .session(session)
            .and_then(Session::opening);
        if method == Method::SessionLiveState {
            assert!(
                !self
                    .pending
                    .values()
                    .any(|(m, s, o)| (*m, s.as_str(), *o) == (method, session, opening)),
                "second live pull for {session}/{opening:?}"
            );
        }
        let id = self.client.send(method, params.clone());
        self.pending.insert(id, (method, session.into(), opening));
        self.check();
        id
    }

    fn dispatch(&mut self, commands: Vec<Command>) -> Vec<RequestId> {
        let ids = commands
            .into_iter()
            .map(|command| {
                let Command::Request { method, params } = command else {
                    panic!("unexpected answer");
                };
                self.send(method, params)
            })
            .collect();
        self.check();
        ids
    }

    fn reply(&mut self, id: RequestId, outcome: Result<Value, &str>) -> Vec<RequestId> {
        self.check();
        assert!(self.pending.remove(&id).is_some());
        let commands = match outcome {
            Ok(result) => self.client.result(id, result),
            Err(code) => self.client.error(id, code),
        };
        assert!(!self.client.store.is_pending(self.client.connection, id));
        self.dispatch(commands)
    }

    fn check(&self) {
        for &id in self.pending.keys() {
            assert!(
                self.client.store.is_pending(self.client.connection, id),
                "another operation retired {id:?}"
            );
        }
    }

    fn finish(&self) {
        assert!(
            self.pending.is_empty(),
            "unanswered operations: {:?}",
            self.pending
        );
    }

    fn hint(&mut self, opening: i64, rev: i64) {
        let commands = self.client.hint(opening, rev);
        self.dispatch(commands);
    }

    fn resolved(&mut self) {
        let commands = self.client.notify(
            "permission/resolved",
            json!({"session_id":"s","ask_id":"a","decision":"allow"}),
        );
        assert!(self.dispatch(commands).is_empty());
        assert!(self.client.answer(json!(11)).is_none());
    }

    fn complete_pulls(&mut self, rev: i64) {
        let pulls: Vec<_> = self
            .pending
            .iter()
            .filter(|(_, (method, _, _))| *method == Method::SessionLiveState)
            .map(|(&id, (_, session, opening))| (id, session.clone(), opening.unwrap()))
            .collect();
        for (id, session, opening) in pulls {
            let mut result = minimal(opening, rev);
            result["state"]["session"]["id"] = json!(session);
            assert!(self.reply(id, Ok(result)).is_empty());
        }
    }
}

fn created() -> Client {
    let mut client = Client::new();
    client.initialize(true);
    client.create();
    client
}

#[test]
fn all_reply_and_notification_interleavings_preserve_operation_ownership() {
    let mut count = 0;
    for method in [Method::SessionClose, Method::SessionDetach] {
        count += permute::<3>(|order| {
            let mut client = created();
            client.reconnect();
            let commands = client.initialize(true);
            let mut race = Race::new(client);
            let [attach] = race.dispatch(commands).try_into().unwrap();
            let retire = race.send(method, json!({"session_id":"s"}));
            let (mut confirmed, mut retired) = (false, false);
            for step in order {
                match step {
                    0 => {
                        race.reply(attach, Ok(attached(2, 0)));
                        confirmed = true;
                    }
                    1 => {
                        race.reply(retire, Ok(json!({})));
                        retired = true;
                    }
                    _ => race.hint(2, 1),
                }
                assert_eq!(
                    race.client.session().subscribed(),
                    confirmed && !retired,
                    "{method:?} {order:?}"
                );
            }
            race.complete_pulls(1);
            assert_eq!(
                race.client.store.load("s").is_some(),
                method == Method::SessionClose
            );
            race.finish();
        });
    }
    count += permute::<3>(|order| {
        let mut client = created();
        let close = client.send(Method::SessionClose, json!({"session_id":"s"}));
        client.result(close, json!({}));
        let load = client.store.load("s").unwrap();
        let mut race = Race::new(client);
        let [load] = race.dispatch(vec![load]).try_into().unwrap();
        let list = race.send(Method::SessionList, json!({}));
        let mut confirmed = false;
        for step in order {
            match step {
                0 => {
                    race.reply(load, Ok(info(3)));
                    confirmed = true;
                }
                1 => {
                    race.reply(list, Ok(closed_list()));
                }
                _ => race.hint(3, 1),
            }
            assert_eq!(
                race.client.session().subscribed(),
                confirmed,
                "load/list {order:?}"
            );
        }
        race.complete_pulls(1);
        assert_eq!(race.client.session().opening(), Some(3));
        assert_eq!(race.client.session().live().applied_rev(), Some(1));
        race.finish();
    });
    count += permute::<3>(|order| {
        let mut race = Race::new(created());
        race.client.ask(json!(11));
        race.hint(2, 1);
        let pull = *race.pending.keys().next().unwrap();
        for step in order {
            match step {
                0 => {
                    race.reply(pull, Err("live_state_too_large"));
                }
                1 => race.hint(2, 2),
                _ => race.resolved(),
            }
            assert!(race.client.session().subscribed());
        }
        assert_eq!(race.pending.len(), 1, "rev 2 not pulled after {order:?}");
        race.complete_pulls(2);
        assert_eq!(race.client.session().live().applied_rev(), Some(2));
        race.finish();
    });
    count += permute::<3>(|order| {
        let mut race = Race::new(created());
        race.client.ask(json!(11));
        let fork = race.send(Method::SessionFork, json!({"session_id":"s"}));
        let close = race.send(Method::SessionClose, json!({"session_id":"s"}));
        let mut child = info(3);
        child["session_id"] = json!("child");
        let (mut forked, mut closed) = (false, false);
        for step in order {
            match step {
                0 => {
                    race.reply(fork, Ok(child.clone()));
                    forked = true;
                }
                1 => {
                    race.reply(close, Ok(json!({})));
                    closed = true;
                }
                _ => race.resolved(),
            }
            assert_eq!(race.client.session().subscribed(), !closed);
            assert_eq!(
                race.client
                    .store
                    .session("child")
                    .is_some_and(Session::subscribed),
                forked
            );
        }
        race.complete_pulls(1);
        race.finish();
    });
    count += permute::<2>(|order| {
        let mut client = created();
        client.reconnect();
        let commands = client.initialize(true);
        let mut race = Race::new(client);
        let [attach] = race.dispatch(commands).try_into().unwrap();
        let old = race.send(Method::SessionHistory, json!({"session_id":"s"}));
        let mut page = None;
        for step in order {
            if step == 0 {
                let [id] = race.reply(attach, Err("attach_reset")).try_into().unwrap();
                page = Some(id);
            } else {
                assert!(race.reply(old, Ok(json!({"has_more":false,"items":[{"seq":11,"type":"message","text":"unrelated"}]}))).is_empty());
            }
            assert!(!race.client.session().subscribed());
        }
        let [pull] = race.reply(page.unwrap(), Ok(json!({"has_more":false,"items":[{"seq":12,"type":"message","text":"recovery"}]}))).try_into().unwrap();
        race.reply(pull, Ok(minimal(2, 1)));
        let s = race.client.session();
        assert!(
            matches!(&s.rows()[0][0], Entry::History(item) if item.text.as_deref() == Some("recovery"))
        );
        assert!(matches!(s.fault(), Some(Fault::RecoveryBlocked { .. })));
        assert!(!s.subscribed());
        race.finish();
    });
    assert_eq!(count, 32);
}
