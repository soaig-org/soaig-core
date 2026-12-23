use std::time::{Duration, Instant};

use regex::bytes::Regex;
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

/// The rules of a route, ready to use.
pub struct AddedRules(Vec<(VariableSpec, Regex)>);

impl AddedRules {
    pub fn compile(rules: &[Rule]) -> Result<Self, String> {
        let compile = |rule: &Rule| Ok((Field::parse(&rule.field)?.target(), pattern::compile(&rule.pattern)?));
        let compiled =
            rules.iter().map(|rule| compile(rule).map_err(|error: String| format!("rule {:?}: {error}", rule.name)));
        compiled.collect::<Result<_, _>>().map(Self)
    }

    /// The rules that match, and the sum of their scores. The request is read again: a
    /// transaction of zentinel-modsec does not show the values that it holds.
    pub fn find(&self, rules: &[Rule], request: &Request, readable: &Readable) -> Result<(Vec<Match>, i64), String> {
        let request = read(request, readable);
        let (response, variables) = (ResponseData::new(), TxCollection::new());
        let resolver = VariableResolver::new(&request, &response, &variables, None, &[], &[]);
        let started = Instant::now();
        let mut found = Vec::new();
        let mut score = 0;
        for (rule, (target, pattern)) in rules.iter().zip(&self.0) {
            if started.elapsed() > BUDGET {
                return Err(format!("the rules of this route take more than {BUDGET:?}"));
            }
            let values = resolver.resolve(target).into_iter();
            let fields = describe(values.filter(|(_, value)| pattern.is_match(value.as_bytes())).map(|(name, _)| name));
            if !fields.is_empty() {
                score += rule.score;
                found.push(Match { name: rule.name.clone(), fields, ..Match::default() });
            }
        }
        Ok((found, score))
    }
}

fn read(request: &Request, readable: &Readable) -> RequestData {
    let mut data = RequestData::new();
    data.set_uri(&String::from_utf8_lossy(readable.target));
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
