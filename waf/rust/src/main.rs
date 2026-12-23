//! Command soaig-waf-rust inspects the requests that the plugin waf gives it.
use std::{path::PathBuf, process::ExitCode};

#[global_allocator]
static ALLOCATOR: mimalloc::MiMalloc = mimalloc::MiMalloc;

fn main() -> ExitCode {
    let arguments: Vec<PathBuf> = std::env::args_os().skip(1).map(PathBuf::from).collect();
    let [socket, rules] = arguments.as_slice() else {
        eprintln!("usage: soaig-waf-rust SOCKET RULES");
        return ExitCode::from(2);
    };
    match soaig_waf_rust::serve(socket, rules) {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("soaig-waf-rust: {error}");
            ExitCode::FAILURE
        }
    }
}
