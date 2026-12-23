//! Windows 交叉链接用的最小 _Unwind_* 桩（panic=abort 下不会被真正调用）。
#![allow(non_snake_case)]

macro_rules! stub_int {
    ($($name:ident),* $(,)?) => {
        $(
            #[no_mangle]
            pub extern "C" fn $name() -> i32 { 0 }
        )*
    };
}

stub_int!(
    _Unwind_Resume,
    _Unwind_RaiseException,
    _Unwind_DeleteException,
    _Unwind_GetLanguageSpecificData,
    _Unwind_GetRegionStart,
    _Unwind_GetTextRelBase,
    _Unwind_GetDataRelBase,
    _Unwind_GetIPInfo,
    _Unwind_GetIP,
    _Unwind_SetIP,
    _Unwind_GetGR,
    _Unwind_SetGR,
    _Unwind_Backtrace,
    _Unwind_FindEnclosingFunction,
);

/// Windows SEH 的 personality routine；panic=abort 时不会被调用，返回 1（ContinueSearch）。
#[no_mangle]
pub extern "C" fn _GCC_specific_handler() -> i32 { 1 }
