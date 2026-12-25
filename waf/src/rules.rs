use std::{
    sync::Arc,
    time::{Duration, Instant},
};

use serde::Deserialize;
use zentinel_modsec::{
    parser::XmlArgsMode,
    variables::{RequestData, ResponseData, TxCollection, VariableResolver},
};

use crate::{
    condition::{CompiledCondition, Condition, Operator},
    engine::{Match, describe},
    limits::Readable,
    request::{Kind, Request},
};

/// Written by the administrator, beside the rules of OWASP. It adds its score when all its
/// conditions are true.
#[derive(Clone, Debug, Deserialize)]
#[serde(from = "WrittenRule")]
pub struct Rule {
    pub name: String,
    pub conditions: Vec<Condition>,
    pub score: i64,
}

/// A rule as the configuration has it: a field and a pattern stand for a single condition.
#[derive(Deserialize)]
struct WrittenRule {
    name: String,
    #[serde(default)]
    field: String,
    #[serde(default)]
    pattern: String,
    #[serde(default)]
    conditions: Vec<Condition>,
    #[serde(default)]
    score: i64,
}

impl From<WrittenRule> for Rule {
    fn from(rule: WrittenRule) -> Self {
        let mut conditions = rule.conditions;
        if conditions.is_empty() {
            conditions.push(Condition {
                field: rule.field,
                operator: Operator::Matches,
                values: vec![rule.pattern],
                not: false,
            });
        }
        Self { name: rule.name, conditions, score: rule.score }
    }
}

/// How long the rules of a route may take for one request. The engine is shared by all
/// the workspaces, and many rules on a large body would keep it busy.
const BUDGET: Duration = Duration::from_secs(1);

/// A rule that is ready to use.
pub struct CompiledRule<'a> {
    pub name: &'a str,
    pub score: i64,
    pub conditions: Vec<Arc<CompiledCondition>>,
}

/// The rules that match, and the sum of their scores. The request is read again: a
/// transaction of zentinel-modsec does not show the values that it holds.
pub fn find(rules: &[CompiledRule], request: &Request, readable: &Readable) -> Result<(Vec<Match>, i64), String> {
    let client = request.client.parse().ok();
    let request = read(request, readable);
    let (response, variables) = (ResponseData::new(), TxCollection::new());
    let resolver = VariableResolver::new(&request, &response, &variables, None, &[], &[]);
    let started = Instant::now();
    let mut found = Vec::new();
    let mut score = 0;
    'rules: for rule in rules {
        let mut fields = Vec::new();
        for condition in &rule.conditions {
            if started.elapsed() > BUDGET {
                return Err(format!("the rules of this route take more than {BUDGET:?}"));
            }
            let Some(names) = condition.find(&resolver, client) else { continue 'rules };
            fields.extend(names);
        }
        score += rule.score;
        found.push(Match { name: rule.name.to_owned(), fields: describe(fields.into_iter()), ..Match::default() });
    }
    Ok((found, score))
}

/// The target with the path that chose the route. Only REQUEST_URI_RAW and REQUEST_LINE
/// keep what the client wrote.
fn routed_target(path: &[u8], target: &[u8]) -> Vec<u8> {
    let end = target.iter().position(|byte| matches!(byte, b'?' | b'#')).unwrap_or(target.len());
    [path, &target[end..]].concat()
}

fn read(request: &Request, readable: &Readable) -> RequestData {
    let mut data = RequestData::new();
    data.set_uri(&String::from_utf8_lossy(&routed_target(&request.path, readable.target)));
    data.uri_raw = String::from_utf8_lossy(readable.target).into_owned();
    data.set_method(&String::from_utf8_lossy(&request.method));
    data.set_protocol(&String::from_utf8_lossy(&request.protocol));
    for (name, value) in &request.headers {
        data.add_header(&String::from_utf8_lossy(name), &String::from_utf8_lossy(value));
    }
    data.append_body(readable.body);
    // What cannot be read was reported by the rules of OWASP. The rest is searched.
    let _ = match Kind::of(&request.media_type()) {
        Kind::Json => data.parse_json_body(),
        Kind::Xml => data.parse_xml_body(XmlArgsMode::Off),
        Kind::Multipart => {
            data.parse_multipart_body(&request.header("content-type"));
            Ok(())
        }
        Kind::Form => {
            data.parse_form_body();
            Ok(())
        }
    };
    data
}
