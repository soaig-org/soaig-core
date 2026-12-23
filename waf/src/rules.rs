use std::{
    sync::Arc,
    time::{Duration, Instant},
};

use regex::Regex;
use serde::Deserialize;
use zentinel_modsec::{
    parser::{VariableSpec, XmlArgsMode},
    variables::{RequestData, ResponseData, TxCollection, VariableResolver},
};

use crate::{
    engine::{Match, describe},
    field::Field,
    limits::Readable,
    pattern,
    request::{Kind, Request},
};

/// Written by the administrator, beside the rules of OWASP. It matches when the pattern
/// is found in one of the values of the field, and then adds its score.
#[derive(Clone, Debug, Default, Deserialize, Eq, Hash, PartialEq)]
pub struct Rule {
    pub name: String,
    pub field: String,
    pub pattern: String,
    #[serde(default)]
    pub score: i64,
}

/// How long the rules of a route may take for one request. The engine is shared by all
/// the workspaces, and many rules on a large body would keep it busy.
const BUDGET: Duration = Duration::from_secs(1);

/// A rule that is ready to use.
pub struct AddedRule {
    name: String,
    score: i64,
    target: VariableSpec,
    pattern: Regex,
}

impl AddedRule {
    pub fn compile(rule: &Rule) -> Result<Self, String> {
        let explain = |error| format!("rule {:?}: {error}", rule.name);
        Ok(Self {
            name: rule.name.clone(),
            score: rule.score,
            target: Field::parse(&rule.field).map_err(explain)?.target(),
            pattern: pattern::compile(&rule.pattern).map_err(explain)?,
        })
    }
}

/// The rules that match, and the sum of their scores. The request is read again: a
/// transaction of zentinel-modsec does not show the values that it holds.
pub fn find(rules: &[Arc<AddedRule>], request: &Request, readable: &Readable) -> Result<(Vec<Match>, i64), String> {
    let request = read(request, readable);
    let (response, variables) = (ResponseData::new(), TxCollection::new());
    let resolver = VariableResolver::new(&request, &response, &variables, None, &[], &[]);
    let started = Instant::now();
    let mut found = Vec::new();
    let mut score = 0;
    for rule in rules {
        if started.elapsed() > BUDGET {
            return Err(format!("the rules of this route take more than {BUDGET:?}"));
        }
        let values = resolver.resolve(&rule.target).into_iter();
        let fields = describe(values.filter(|(_, value)| rule.pattern.is_match(value)).map(|(name, _)| name));
        if !fields.is_empty() {
            score += rule.score;
            found.push(Match { name: rule.name.clone(), fields, ..Match::default() });
        }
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
