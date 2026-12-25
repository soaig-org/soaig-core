//! The cases of `../engine_test.go`, on the engine in Rust. `rules.sh crs` gives the rules.
use std::{path::Path, sync::LazyLock, time::Instant};

use serde_json::{Value, json};
use soaig_waf::{Engine, Exception, Request, Rule, Settings, Verdict};

static ENGINE: LazyLock<Engine> = LazyLock::new(|| Engine::new(Path::new(concat!(env!("CARGO_MANIFEST_DIR"), "/crs"))));

const JSON: &str = "application/json";
const SQL: &str = "/?a=1%27%20OR%20%271%27=%271";

fn request(method: &str, target: &str, kind: &str, body: &str) -> Request {
    let mut headers = vec![("host", "api.test".to_owned()), ("user-agent", "test".into()), ("accept", "*/*".into())];
    if !body.is_empty() {
        headers.extend([("content-type", kind.to_owned()), ("content-length", body.len().to_string())]);
    }
    Request {
        method: method.into(),
        target: target.into(),
        path: target.split('?').next().unwrap().into(),
        client: "192.0.2.7".into(),
        protocol: "HTTP/1.1".into(),
        headers: headers.into_iter().map(|(name, value)| (name.into(), value.into())).collect(),
        body: body.into(),
    }
}

fn settings() -> Settings {
    Settings { paranoia_level: 1, threshold: 5, ..Settings::default() }
}

fn with_rules(rules: Vec<Rule>) -> Settings {
    Settings { rules, ..settings() }
}

fn read_rule(rule: &Value) -> Rule {
    serde_json::from_value(rule.clone()).unwrap()
}

fn rule(name: &str, field: &str, pattern: &str, score: i64) -> Rule {
    read_rule(&json!({"name": name, "field": field, "pattern": pattern, "score": score}))
}

fn inspect(request: &Request, settings: &Settings) -> Verdict {
    ENGINE.inspect(request, settings).unwrap()
}

#[test]
fn finds_the_attacks() {
    for (name, request, status, id) in [
        ("harmless", request("GET", "/orders/42?sort=name", "", ""), 0, 0),
        ("JSON", request("PATCH", "/orders/42", JSON, r#"{"name":"Marie","quantity":2}"#), 0, 0),
        ("dialect of JSON", request("PATCH", "/orders/42", "application/merge-patch+json", r#"{"quantity":2}"#), 0, 0),
        ("DELETE", request("DELETE", "/orders/42", "", ""), 0, 0),
        ("SQL in the query", request("GET", SQL, "", ""), 403, 942_100),
        ("SQL in JSON", request("POST", "/orders", JSON, r#"{"a":[{"b":"1' OR '1'='1"}]}"#), 403, 942_100),
        (
            "SQL in the dialects",
            request("POST", "/orders", "application/vnd.api+json", r#"{"a":"1' OR '1'='1"}"#),
            403,
            942_100,
        ),
        ("script", request("POST", "/orders", JSON, r#"{"note":"<script>alert(1)</script>"}"#), 403, 941_100),
        ("XML", request("POST", "/orders", "text/xml", "<a><b>1' OR '1'='1</b></a>"), 403, 942_100),
        ("path", request("GET", "/files?name=../../etc/passwd", "", ""), 403, 930_120),
        ("command", request("POST", "/", "application/x-www-form-urlencoded", "a=;cat%20/etc/passwd"), 403, 930_120),
        ("JSON not finished", request("POST", "/orders", JSON, r#"{"a":"#), 400, 200_002),
        ("XML without a root", request("POST", "/orders", "text/xml", "test"), 400, 200_002),
        ("unknown type", request("POST", "/orders", "application/octet-stream", "abc"), 403, 920_420),
    ] {
        let verdict = inspect(&request, &settings());
        let found = verdict.rules.iter().any(|found| found.id == id);
        assert!(verdict.status == status && found == (id != 0) && !verdict.incomplete, "{name}: {verdict:?}");
        assert_eq!(verdict.rules.is_empty(), id == 0, "{name}: {verdict:?}");
    }
}

#[test]
fn follows_the_settings() {
    let attack = request("POST", "/orders", JSON, r#"{"items":[{"note":"1' OR '1'='1"}]}"#);
    let field = "ARGS:json.items.0.note";
    let verdict = inspect(&attack, &settings());
    assert!(verdict.score == 5 && verdict.rules.len() == 1 && verdict.rules[0].fields == [field], "{verdict:?}");
    let verdict = inspect(&attack, &Settings { threshold: 6, ..settings() });
    assert_eq!((verdict.status, verdict.score), (0, 5));
    assert!(inspect(&attack, &Settings { paranoia_level: 2, ..settings() }).rules.len() >= 2);
    for (rule, field, status) in [
        (942_100, "", 0),
        (942_100, field, 0),
        (942_100, "ARGS:json.items.*.note", 0),
        (942_100, "ARGS", 0),
        (942_100, "ARGS:json.items.*.title", 403),
        (942_100, "ARGS:json.items.0.no", 403),
        (941_100, "", 403),
    ] {
        let exceptions = vec![Exception { rule, field: field.into() }];
        assert_eq!(inspect(&attack, &Settings { exceptions, ..settings() }).status, status, "{rule} {field}");
    }
    assert_eq!(inspect(&attack, &settings()).status, 403, "the exceptions of a route are not the ones of the next");
    for field in ["NOTHING:a", ":*"] {
        let exceptions = vec![Exception { rule: 942_100, field: field.into() }];
        assert!(ENGINE.inspect(&attack, &Settings { exceptions, ..settings() }).is_err(), "{field}");
    }
}

/// A tag with the name of a Java class is not an attack, and its text can be one.
#[test]
fn reads_the_values_of_a_document_and_not_its_tags() {
    let tags = request("POST", "/", "text/xml", "<java.lang.Runtime>1</java.lang.Runtime>");
    assert_eq!(inspect(&tags, &settings()).status, 0);
    let text = request("POST", "/", "text/xml", "<a>java.lang.Runtime</a>");
    assert_eq!(inspect(&text, &settings()).status, 403);
}

/// The exceptions written with the names that Coraza gives still work.
#[test]
fn an_exception_covers_the_texts_or_the_attributes_of_xml() {
    let text = request("POST", "/", "text/xml", "<a><b>1' OR '1'='1</b></a>");
    let attribute = request("POST", "/", "text/xml", r#"<a b="java.lang.Runtime"/>"#);
    for (request, rule, field, found) in [
        (&text, 942_100, "XML:/*", false),
        (&text, 942_100, "XML://@*", true),
        (&attribute, 944_100, "XML://@*", false),
        (&attribute, 944_100, "XML:/*", true),
    ] {
        let exceptions = vec![Exception { rule, field: field.into() }];
        let verdict = inspect(request, &Settings { exceptions, ..settings() });
        assert_eq!(verdict.rules.iter().any(|found| u64::from(found.id) == rule), found, "{field}: {verdict:?}");
    }
}

/// The names that the logs give have to work as exceptions.
#[test]
fn an_exception_takes_the_name_of_the_logs() {
    for (attack, id) in [
        (request("POST", "/", "text/xml", "<a><b>1' OR '1'='1</b></a>"), 942_100),
        (request("POST", "/", "application/x-www-form-urlencoded", "a%2Fb=1%27%20OR%20%271%27=%271"), 942_100),
        (request("GET", SQL, "", ""), 942_100),
    ] {
        let verdict = inspect(&attack, &settings());
        let Some(found) = verdict.rules.iter().find(|found| found.id == id) else { panic!("{verdict:?}") };
        let exceptions = found.fields.iter().map(|field| Exception { rule: id.into(), field: field.clone() }).collect();
        let after = inspect(&attack, &Settings { exceptions, ..settings() });
        assert!(after.rules.iter().all(|found| found.id != id), "{verdict:?} then {after:?}");
    }
}

#[test]
fn applies_the_rules_of_the_administrator() {
    let order = request(
        "POST",
        "/legacy/orders?coupon=FREE-2024",
        JSON,
        r#"{"items":[{"note":"call Ada"},{"note":"wire money"}]}"#,
    );
    let xml = request("POST", "/", "text/xml", r#"<a b="wire"/>"#);
    for (request, field, pattern, fields) in [
        (&order, "ARGS", "^FREE-", &["ARGS:coupon"][..]),
        (&order, "ARGS:coupon", "^FREE-", &["ARGS:coupon"]),
        (&order, "ARGS:json.items.*.note", "(?i)WIRE", &["ARGS:json.items.1.note"]),
        (&order, "REQUEST_HEADERS:Content-Type", "json", &["REQUEST_HEADERS:content-type"]),
        (&order, "REQUEST_FILENAME", "^/legacy/", &["REQUEST_FILENAME"]),
        (&xml, "XML", "wire", &["XML:/a/@b"]),
        (&order, "ARGS:note", "wire", &[]),
        (&order, "ARGS", "nothing", &[]),
    ] {
        let verdict = inspect(request, &with_rules(vec![rule("mine", field, pattern, 5)]));
        if fields.is_empty() {
            assert!(verdict.status == 0 && verdict.rules.is_empty(), "{field} {pattern}: {verdict:?}");
            continue;
        }
        assert!(verdict.status == 403 && verdict.score == 5 && verdict.rules.len() == 1, "{field}: {verdict:?}");
        assert!(verdict.rules[0].name == "mine" && verdict.rules[0].fields == fields, "{field}: {verdict:?}");
    }
}

/// The gateway simplifies the path before it chooses the route.
#[test]
fn reads_the_path_that_chose_the_route() {
    let mut order = request("GET", "/orders/../legacy//a%20b?c=1", "", "");
    order.path = "/legacy/a%20b".into();
    for (field, pattern, found) in [
        ("REQUEST_FILENAME", "^/legacy/a b$", true),
        ("REQUEST_BASENAME", "^a b$", true),
        ("REQUEST_URI", "^/legacy/a b[?]c=1$", true),
        ("REQUEST_FILENAME", "orders", false),
        ("REQUEST_URI_RAW", "^/orders/[.][.]/legacy//a%20b[?]c=1$", true),
        ("REQUEST_LINE", "^GET /orders/[.][.]/legacy//", true),
        ("ARGS:c", "^1$", true),
    ] {
        let verdict = inspect(&order, &with_rules(vec![rule("mine", field, pattern, 1)]));
        assert_eq!(verdict.rules.iter().any(|rule| rule.name == "mine"), found, "{field} {pattern}: {verdict:?}");
    }
}

#[test]
fn a_rule_matches_when_all_its_conditions_are_true() {
    let order = request("POST", "/admin/orders?coupon=FREE-1&note=a", JSON, r#"{"note":"wire"}"#);
    let path = json!({"field": "REQUEST_FILENAME", "operator": "starts_with", "values": ["/admin"]});
    for (condition, fields) in [
        (json!({"field": "REQUEST_METHOD", "operator": "equals", "values": ["PUT", "POST"]}), &["REQUEST_METHOD"][..]),
        (json!({"field": "REQUEST_METHOD", "operator": "equals", "values": ["POS"]}), &[]),
        (json!({"field": "ARGS", "operator": "contains", "values": ["REE", "ir"]}), &["ARGS:coupon", "ARGS:json.note"]),
        (json!({"field": "ARGS:coupon", "operator": "ends_with", "values": ["-1"]}), &["ARGS:coupon"]),
        (json!({"field": "ARGS:coupon", "operator": "starts_with", "values": ["free"]}), &[]),
        (json!({"field": "ARGS:coupon", "operator": "matches", "values": ["(?i)^free"]}), &["ARGS:coupon"]),
        (json!({"field": "ARGS:coupon", "operator": "contains", "values": ["REE"], "not": true}), &[]),
        (json!({"field": "ARGS:coupon", "operator": "contains", "values": ["paid"], "not": true}), &["ARGS:coupon"]),
        (
            json!({"field": "REQUEST_HEADERS:x-csrf", "operator": "matches", "values": ["."], "not": true}),
            &["REQUEST_HEADERS:x-csrf"],
        ),
        (
            json!({"field": "CLIENT_IP", "operator": "in_range", "values": ["10.0.0.0/8", "192.0.2.0/24"]}),
            &["CLIENT_IP"],
        ),
        (json!({"field": "CLIENT_IP", "operator": "in_range", "values": ["192.0.2.0/24"], "not": true}), &[]),
        (json!({"field": "CLIENT_IP", "operator": "in_range", "values": ["10.0.0.0/8"], "not": true}), &["CLIENT_IP"]),
    ] {
        let rule = json!({"name": "mine", "score": 5, "conditions": [path, condition]});
        let verdict = inspect(&order, &with_rules(vec![read_rule(&rule)]));
        assert_eq!(verdict.status, if fields.is_empty() { 0 } else { 403 }, "{condition}: {verdict:?}");
        let found: Vec<_> = verdict.rules.iter().flat_map(|rule| rule.fields.iter().skip(1)).collect();
        assert_eq!(found, fields, "{condition}: {verdict:?}");
    }
}

/// An address that cannot be read is in no range.
#[test]
fn a_range_needs_an_address() {
    let mut unknown = request("GET", "/", "", "");
    unknown.client = "unix:".into();
    for (not, status) in [(false, 0), (true, 403)] {
        let condition =
            json!({"field": "CLIENT_IP", "operator": "in_range", "values": ["0.0.0.0/0", "::/0"], "not": not});
        let rule = json!({"name": "mine", "score": 5, "conditions": [condition]});
        assert_eq!(inspect(&unknown, &with_rules(vec![read_rule(&rule)])).status, status);
    }
}

#[test]
fn adds_the_scores() {
    let settings = with_rules(vec![rule("coupon", "ARGS:coupon", "^FREE", 2), rule("note", "ARGS:note", "wire", 3)]);
    for (target, status, score) in [
        ("/?coupon=FREE", 0, 2),
        ("/?coupon=FREE&note=wire", 403, 5),
        ("/?coupon=FREE&id=1%27%20OR%20%271%27=%271", 403, 7),
        ("/?coupon=paid&note=call", 0, 0),
    ] {
        let verdict = inspect(&request("GET", target, "", ""), &settings);
        assert_eq!((verdict.status, verdict.score), (status, score), "{target}");
    }
    assert_eq!(inspect(&request("POST", "/?coupon=FREE&note=wire", JSON, r#"{"a":"#), &settings).status, 400);
    let range = json!({"name": "a", "conditions": [{"field": "CLIENT_IP", "operator": "in_range", "values": ["a"]}]});
    for bad in [rule("a", "NOTHING", "a", 5), rule("a", "ARGS", "(", 5), read_rule(&range)] {
        assert!(ENGINE.inspect(&request("GET", "/", "", ""), &with_rules(vec![bad])).is_err());
    }
}

#[test]
fn reads_the_forms() {
    let settings = with_rules(vec![rule("mine", "ARGS:note", "wire", 5)]);
    let part = "--b\r\nContent-Disposition: form-data; name=\"note\"\r\n\r\nwire\r\n--b--\r\n";
    for (kind, body) in [("application/x-www-form-urlencoded", "note=wire"), ("multipart/form-data; boundary=b", part)]
    {
        let verdict = inspect(&request("POST", "/", kind, body), &settings);
        assert_eq!((verdict.status, &*verdict.rules[0].name), (403, "mine"), "{kind}: {verdict:?}");
    }
}

/// The engine is shared: expensive rules must not keep it for themselves.
#[test]
fn bounds_the_time_of_the_rules() {
    let rules = (0..50).map(|index| rule("slow", "ARGS", &format!(r"\pL{{0,240}}{index}$"), 1)).collect();
    let slow = request("POST", "/", JSON, &format!(r#"{{"a":"{}"}}"#, "a".repeat(100_000)));
    let settings = with_rules(rules);
    let _ = ENGINE.inspect(&request("GET", "/", "", ""), &settings);
    let started = Instant::now();
    let error = ENGINE.inspect(&slow, &settings).unwrap_err();
    assert!(
        error.contains("take more than") && started.elapsed().as_secs() < 10,
        "{error} after {:?}",
        started.elapsed()
    );
}

/// More rules than the engine keeps.
#[test]
fn compiles_the_rules_again() {
    for index in 0..600 {
        let settings = with_rules(vec![rule("mine", "ARGS:a", &format!("^{index}$"), 5)]);
        assert_eq!(inspect(&request("GET", &format!("/?a={index}"), "", ""), &settings).status, 403, "{index}");
    }
}

/// A byte that is not valid UTF-8 counts for a character, as in Go: it must not hide a text.
#[test]
fn reads_what_is_not_utf_8() {
    let settings = with_rules(vec![rule("mine", "ARGS", "^a.é$", 5)]);
    for (target, status) in [("/?q=a%FF%C3%A9", 403), ("/?q=a%FF%FF%C3%A9", 0), ("/?q=a%FFe", 0)] {
        assert_eq!(inspect(&request("GET", target, "", ""), &settings).status, status, "{target}");
    }
}

/// A field that the schema of the plugin accepts must not make the inspections fail.
#[test]
fn knows_the_fields_of_the_schema() {
    let schema = include_str!("../../plugins/waf/schema.json");
    let names = schema.split("\"^(").nth(1).and_then(|text| text.split(')').next()).unwrap();
    for name in names.split('|') {
        let field = format!("{name}:a");
        let exceptions = vec![Exception { rule: 942_100, field: field.clone() }];
        let settings = Settings { exceptions, ..with_rules(vec![rule("any", &field, "a", 5)]) };
        ENGINE.inspect(&request("GET", "/", "", ""), &settings).unwrap();
    }
    // The fields and the operators of the conditions.
    let schema: Value = serde_json::from_str(schema).unwrap();
    let condition = &schema["properties"]["rules"]["items"]["properties"]["conditions"]["items"]["properties"];
    assert!(condition["field"]["pattern"].as_str().unwrap().contains(&format!("({names})")));
    for operator in condition["operator"]["enum"].as_array().unwrap() {
        let field = if operator == "in_range" { "CLIENT_IP" } else { "REQUEST_METHOD" };
        let rule = json!({"name": "any", "conditions": [{"field": field, "operator": operator, "values": ["::1"]}]});
        inspect(&request("GET", "/", "", ""), &with_rules(vec![read_rule(&rule)]));
    }
}

#[test]
fn keeps_to_the_limits() {
    let verdict = inspect(&request("POST", "/", JSON, &format!("[{}1]", "1,".repeat(1000))), &settings());
    assert!(verdict.status == 0 && verdict.incomplete, "{verdict:?}");
    let verdict = inspect(&request("POST", "/", JSON, &format!("[{}1]", "1,".repeat(5000))), &settings());
    assert!(verdict.status == 0 && verdict.incomplete, "more values than zentinel-modsec reads: {verdict:?}");
    let name = "n".repeat(500);
    let verdict = inspect(&request("GET", &format!("/?{name}=1%27%20OR%20%271%27=%271"), "", ""), &settings());
    assert_eq!(verdict.rules[0].fields[0].len(), 100);
    assert_eq!(inspect(&request("POST", "/", JSON, &"a".repeat((1 << 20) + 1)), &settings()).status, 413);
}

/// The logs must not repeat what the client sent.
#[test]
fn a_verdict_holds_no_value() {
    let verdict = inspect(&request("GET", "/?password=hunter2%27%20OR%20%271%27=%271", "", ""), &settings());
    assert!(!verdict.rules.is_empty() && !format!("{verdict:?}").contains("hunter2"), "{verdict:?}");
}
