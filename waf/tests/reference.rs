//! Compares the engine with the tests of OWASP, and with Coraza on the same requests.
//! `go run ./waf/reference > waf/reference.jsonl` writes them.
use std::{path::Path, thread};

use serde::Deserialize;
use soaig_waf::{Engine, Request, Settings};

/// Tests that give another result here.
const OTHER_RESULTS: &[(&str, &str)] = &[
    ("911100-6", "the routes choose the methods"),
    ("920181-1", "the test expects a server that corrects the headers"),
    ("920250-1", "the check of UTF-8 is an option of the rules, left off"),
    ("920250-2", "the same"),
    ("920250-3", "the same"),
    ("920250-4", "the same"),
    ("920360-1", "the limits of the arguments are options of the rules, left off"),
    ("920370-1", "the same"),
    ("920380-1", "the same"),
    ("920390-1", "the same"),
    ("920400-1", "the limits of the files are options of the rules, left off"),
    ("920410-1", "the same"),
    ("920420-19", "this type of JSON is allowed"),
    ("920430-5", "nginx answers HTTP/0.9 itself"),
    ("920640-5", "the test expects a server that corrects the headers"),
    ("921140-1", "the test expects a server that refuses the request"),
    ("949110-1", "the score is not a rule that finds something"),
    ("949110-4", "the same"),
];

/// Requests that Coraza answers with another status.
const OTHER_STATUSES: &[(&str, &str)] = &[
    ("920100-2", "spaces before the method, which nginx refuses"),
    ("920100-16", "934110 finds the address of localhost in the target"),
    ("920120-39", "a file without a name is refused as not readable"),
    ("920120-41", "the rule finds it, where Coraza cannot read the body"),
    ("920121-7", "the same"),
    ("920470-12", "a multipart body that is empty is refused as not readable"),
    ("922120-1", "the rule finds it, where Coraza cannot read the body"),
    ("922130-5", "a part without its header is refused as not readable"),
    ("932238-8", "932340 matches at each line"),
    ("932238-9", "the same"),
];

#[derive(Deserialize)]
struct Case {
    name: String,
    /// What the plugin sends, with a character for each byte.
    message: String,
    expected: Option<Vec<u32>>,
    unexpected: Option<Vec<u32>>,
    status: u16,
}

impl Case {
    fn request(&self) -> Request {
        let bytes: Vec<u8> = self.message.chars().map(|char| u8::try_from(char).unwrap()).collect();
        Request::parse(&bytes).unwrap()
    }

    /// Describes what is not in the lists above, or no longer.
    fn check(&self, engine: &Engine) -> Vec<String> {
        let request = self.request();
        let inspect = |paranoia_level, threshold| {
            engine.inspect(&request, &Settings { paranoia_level, threshold, ..Settings::default() }).unwrap()
        };
        let every_rule = inspect(4, 10_000);
        let found = |id: &u32| every_rule.rules.iter().any(|rule| rule.id == *id);
        let passes = self.expected.iter().flatten().all(found) && !self.unexpected.iter().flatten().any(found);
        let status = inspect(1, 5).status;
        let mut surprises = Vec::new();
        if passes == is_listed(OTHER_RESULTS, &self.name) {
            surprises.push(format!("{}: passes = {passes}", self.name));
        }
        if (status == self.status) == is_listed(OTHER_STATUSES, &self.name) {
            surprises.push(format!("{}: status {status}, and {} with Coraza", self.name, self.status));
        }
        surprises
    }
}

fn is_listed(list: &[(&str, &str)], name: &str) -> bool {
    list.iter().any(|(listed, _)| *listed == name)
}

#[test]
fn agrees_with_the_tests_of_owasp_and_with_coraza() {
    let folder = Path::new(env!("CARGO_MANIFEST_DIR"));
    let text = std::fs::read_to_string(folder.join("reference.jsonl")).expect("run waf/reference first");
    let cases: Vec<Case> = text.lines().map(|line| serde_json::from_str(line).unwrap()).collect();
    assert!(cases.len() > 4000, "only {} requests", cases.len());
    let engine = Engine::new(&folder.join("crs"));
    let size = cases.len().div_ceil(thread::available_parallelism().unwrap().get());
    let surprises: Vec<String> = thread::scope(|scope| {
        let parts: Vec<_> = cases
            .chunks(size)
            .map(|part| scope.spawn(|| part.iter().flat_map(|case| case.check(&engine)).collect::<Vec<_>>()))
            .collect();
        parts.into_iter().flat_map(|part| part.join().unwrap()).collect()
    });
    assert!(surprises.is_empty(), "{}", surprises.join("\n"));
}
