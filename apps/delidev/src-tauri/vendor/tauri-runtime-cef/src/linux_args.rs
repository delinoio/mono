// SPDX-License-Identifier: Apache-2.0

use std::{
  ffi::{CString, OsString, c_char},
  os::unix::ffi::OsStringExt,
};

use cef::{CommandLine, MainArgs, args::Args};

/// Owns the native argv storage that CEF borrows during browser and helper
/// startup. Remove this backport when the pinned CEF constructor accepts native
/// Linux arguments.
pub(super) struct ProcessArgs {
  _strings: Vec<Vec<u8>>,
  _argv: Vec<*mut c_char>,
  args: Args,
}

impl ProcessArgs {
  pub(super) fn new() -> Self {
    Self::from_os_args(std::env::args_os())
  }

  fn from_os_args(args: impl IntoIterator<Item = OsString>) -> Self {
    let mut strings: Vec<_> = args
      .into_iter()
      .map(|arg| {
        CString::new(arg.into_vec())
          .expect("process arguments cannot contain NUL bytes")
          .into_bytes_with_nul()
      })
      .collect();
    let mut argv: Vec<_> = strings
      .iter_mut()
      .map(|arg| arg.as_mut_ptr().cast())
      .collect();
    let argc = argv.len().try_into().expect("too many process arguments");
    argv.push(std::ptr::null_mut());
    let args = Args::from(MainArgs {
      argc,
      argv: argv.as_mut_ptr(),
    });

    Self {
      _strings: strings,
      _argv: argv,
      args,
    }
  }

  pub(super) fn as_main_args(&self) -> &MainArgs {
    self.args.as_main_args()
  }

  pub(super) fn as_cmd_line(&self) -> Option<CommandLine> {
    self.args.as_cmd_line()
  }
}

#[cfg(test)]
mod tests {
  use std::ffi::CStr;

  use super::*;

  #[test]
  fn preserves_native_browser_and_helper_arguments() {
    for expected in [
      vec![b"./delidev-\xff".as_slice(), b"argument-\xfe".as_slice()],
      vec![b"./delidev-\xff".as_slice(), b"--type=renderer".as_slice()],
    ] {
      let args =
        ProcessArgs::from_os_args(expected.iter().map(|arg| OsString::from_vec(arg.to_vec())));
      let main_args = args.as_main_args();
      assert_eq!(main_args.argc as usize, expected.len());

      // ProcessArgs owns the vector and its NUL-terminated strings for these
      // reads.
      let argv = unsafe { std::slice::from_raw_parts(main_args.argv, expected.len() + 1) };
      for (ptr, expected) in argv.iter().zip(expected) {
        assert_eq!(unsafe { CStr::from_ptr(*ptr) }.to_bytes(), expected);
      }
      assert!(argv.last().unwrap().is_null());
    }
  }
}
