use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};
use zentinel_modsec::{
    CompiledRuleset, ModSecurity, Transaction,
    error::SourceLocation,
    parser::{Directive, Parser, RuleIdSelector, UpdateTargetById},
    variables::{Collection, MutableCollection},
};

use crate::{
    cache::Cache,
    condition::{CompiledCondition, Condition},
    field::Field,
    limits::{self, Readable},
    request::Request,
    rules::{self, CompiledRule, Rule},
};

const DIRECTIVES: &str = include_str!("../rules.conf");

/// The plugin never sends a larger body.
const MAX_BODY: usize = 1 << 20;

/// Rules that match without finding anything: the ones that add up the score, and the one
/// that counts the values.
const FIRST_SCORING_RULE: u32 = 949_000;
const TOO_MANY_VALUES: &str = "200004";

/// A client chooses the names of its fields, and how many of them match.
const MAX_FIELDS: usize = 5;
const MAX_FIELD_LENGTH: usize = 100;

/// Sets of exceptions kept compiled. Each one takes up to 10 MB.
const MAX_RULESETS: usize = 32;

/// Conditions of the administrators kept compiled, some tens of kilobytes each for most:
/// each one has a regular expression at most.
const MAX_CONDITIONS: usize = 500;

/// The choices of a route.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct Settings {
    #[serde(default)]
    pub paranoia_level: u8,
    #[serde(default)]
    pub threshold: i64,
    #[serde(default)]
    pub exceptions: Vec<Exception>,
    #[serde(default)]
    pub rules: Vec<Rule>,
    /// How long the gateway waits for the verdict, in milliseconds.
    #[serde(default)]
    pub timeout: u64,
}

/// Turns a rule off, or only for a field such as "ARGS:comment". A "*" in the field
/// stands for any text.
#[derive(Clone, Debug, Deserialize, Eq, Hash, PartialEq)]
pub struct Exception {
    pub rule: u64,
    #[serde(default)]
    pub field: String,
}

/// The result of an inspection.
#[derive(Debug, Default, Serialize)]
pub struct Verdict {
    /// Status to answer, or 0 when the request may pass.
    pub status: u16,
    pub score: i64,
    /// Whether the request has more values than the engine reads.
    pub incomplete: bool,
    pub rules: Vec<Match>,
}

/// A rule that found something. It never holds the text that it found, which may be a
/// secret.
#[derive(Debug, Default, Serialize)]
pub struct Match {
    #[serde(skip_serializing_if = "is_zero")]
    pub id: u32,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub message: String,
    /// Name of a rule of the administrator, which has no number.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub name: String,
    pub fields: Vec<String>,
}

// The signature is the one that serde calls.
#[allow(clippy::trivially_copy_pass_by_ref)]
fn is_zero(id: &u32) -> bool {
    *id == 0
}

/// Holds the compiled rules, which the requests share.
pub struct Engine {
    folder: PathBuf,
    rulesets: Cache<Vec<Exception>, ModSecurity>,
    conditions: Cache<Condition, CompiledCondition>,
}

impl Engine {
    /// The rules of OWASP are read in the folder at the first inspection.
    pub fn new(folder: &Path) -> Self {
        Self { folder: folder.into(), rulesets: Cache::new(MAX_RULESETS), conditions: Cache::new(MAX_CONDITIONS) }
    }

    /// Evaluates the rules on a request.
    pub fn inspect(&self, request: &Request, settings: &Settings) -> Result<Verdict, String> {
        if request.body.len() > MAX_BODY {
            return Ok(Verdict { status: 413, ..Verdict::default() });
        }
        let rules = self.rulesets.get(&settings.exceptions, || self.compile(&settings.exceptions))?;
        let readable = limits::readable(request);
        let variables = [
            ("blocking_paranoia_level", settings.paranoia_level.to_string()),
            ("inbound_anomaly_score_threshold", settings.threshold.to_string()),
        ];
        let transaction = inspect(&rules, request, &readable, &variables)?;
        let mut verdict = Verdict {
            status: transaction.intervention().map_or(0, |intervention| intervention.status),
            score: number(&transaction, "blocking_inbound_anomaly_score"),
            incomplete: readable.incomplete || transaction.matched_rules().iter().any(|id| id == TOO_MANY_VALUES),
            rules: matches(&transaction),
        };
        self.add_rules(request, &readable, settings, &mut verdict)?;
        Ok(verdict)
    }

    /// Completes the verdict with the rules of the administrator. They come first in the
    /// list, which the logs cut.
    fn add_rules(
        &self,
        request: &Request,
        readable: &Readable,
        settings: &Settings,
        verdict: &mut Verdict,
    ) -> Result<(), String> {
        if settings.rules.is_empty() {
            return Ok(());
        }
        let rules = settings.rules.iter().map(|rule| self.compile_rule(rule)).collect::<Result<Vec<_>, _>>()?;
        let (found, score) = rules::find(&rules, request, readable)?;
        verdict.score += score;
        if !found.is_empty() && verdict.status == 0 && verdict.score >= settings.threshold {
            verdict.status = 403;
        }
        verdict.rules.splice(0..0, found);
        Ok(())
    }

    fn compile_rule<'a>(&self, rule: &'a Rule) -> Result<CompiledRule<'a>, String> {
        let compile = |condition: &Condition| self.conditions.get(condition, || CompiledCondition::compile(condition));
        let conditions = rule.conditions.iter().map(compile).collect::<Result<_, _>>();
        let conditions = conditions.map_err(|error| format!("rule {:?}: {error}", rule.name))?;
        Ok(CompiledRule { name: &rule.name, score: rule.score, conditions })
    }

    /// The exceptions are part of the compiled rules: zentinel-modsec has none for a
    /// single request.
    fn compile(&self, exceptions: &[Exception]) -> Result<ModSecurity, String> {
        let mut parser = Parser::new();
        let text = DIRECTIVES.replace("{rules}", &self.folder.to_string_lossy());
        parser.parse(&text).map_err(|error| format!("read the rules: {error}"))?;
        let mut directives = parser.into_directives();
        for exception in exceptions {
            directives.push(exception.directive()?);
        }
        let ruleset = CompiledRuleset::compile(directives).map_err(|error| format!("compile the rules: {error}"))?;
        Ok(ModSecurity::new(ruleset))
    }
}

impl Exception {
    fn directive(&self) -> Result<Directive, String> {
        let ids = vec![RuleIdSelector::Single(self.rule)];
        if self.field.is_empty() {
            return Ok(Directive::SecRuleRemoveById(ids));
        }
        let field = Field::parse(&self.field).map_err(|error| format!("exception for {}: {error}", self.rule))?;
        Ok(Directive::SecRuleUpdateTargetById(UpdateTargetById {
            ids,
            additions: Vec::new(),
            exclusions: vec![field.exclusion()],
            replaced: None,
            location: SourceLocation::default(),
        }))
    }
}

/// Runs the rules on a request, until one of them refuses it.
fn inspect(
    rules: &ModSecurity,
    request: &Request,
    readable: &Readable,
    variables: &[(&str, String)],
) -> Result<Transaction, String> {
    let mut transaction = rules.new_transaction();
    for (name, value) in variables {
        transaction.tx_mut().set((*name).to_owned(), value.clone());
    }
    evaluate(&mut transaction, request, readable).map_err(|error| error.to_string())?;
    Ok(transaction)
}

fn evaluate(transaction: &mut Transaction, request: &Request, readable: &Readable) -> zentinel_modsec::Result<()> {
    transaction.process_uri_bytes(readable.target, &request.method, &request.protocol)?;
    for (name, value) in &request.headers {
        transaction.add_request_header_bytes(name, value)?;
    }
    transaction.process_request_headers()?;
    if !transaction.has_intervention() {
        transaction.append_request_body(readable.body)?;
        transaction.process_request_body()?;
    }
    Ok(())
}

fn matches(transaction: &Transaction) -> Vec<Match> {
    let found = transaction.messages().iter().filter_map(|message| {
        let text = message.msg.as_ref().filter(|text| !text.is_empty())?;
        let id = message.rule_id.as_ref()?;
        let number = id.parse().ok().filter(|number| *number < FIRST_SCORING_RULE)?;
        let data = transaction
            .matched_data()
            .iter()
            .filter(|data| data.rule_id.as_ref() == Some(id))
            .map(|data| data.variable.clone());
        Some(Match { id: number, message: text.clone(), fields: describe(data), ..Match::default() })
    });
    found.collect()
}

/// The names of the fields that matched, without the variables of the rules. zentinel-modsec
/// only gives the first field of each rule of OWASP.
pub fn describe(names: impl Iterator<Item = String>) -> Vec<String> {
    let fields = names.filter(|name| !name.starts_with("TX:")).take(MAX_FIELDS);
    fields.map(|name| name[..name.floor_char_boundary(MAX_FIELD_LENGTH)].to_owned()).collect()
}

/// Reads a counter of the rules, which is absent when a phase did not run.
fn number(transaction: &Transaction, name: &str) -> i64 {
    let values = transaction.tx().get(name).unwrap_or_default();
    values.first().and_then(|value| value.parse().ok()).unwrap_or(0)
}
