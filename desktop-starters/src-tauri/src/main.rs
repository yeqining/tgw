#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::{
    io::{BufRead, BufReader, Read},
    process::{ChildStdin, Command, Stdio},
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc, Mutex,
    },
    time::Duration,
};
use tauri::{
    webview::NewWindowResponse, AppHandle, Manager, RunEvent, Url, WebviewUrl, WebviewWindowBuilder,
};
use tauri_plugin_dialog::{
    DialogExt, MessageDialogButtons, MessageDialogKind, MessageDialogResult,
};
use tauri_plugin_window_state::StateFlags;

#[derive(Default)]
struct Gateway {
    input: Mutex<Option<ChildStdin>>,
    finished: Mutex<Option<mpsc::Receiver<()>>>,
    closing: AtomicBool,
    prompting: AtomicBool,
}

fn startup(line: &str) -> Result<Url, String> {
    if let Some(port) = line
        .strip_prefix("TGW_DESKTOP_ERROR port ")
        .and_then(|s| s.parse::<u16>().ok())
    {
        return Err(format!(
            "本机端口 {port} 不可用。请关闭占用该端口的程序，或设置 TGW_DESKTOP_PORT 后重试。"
        ));
    }
    match line {
        "TGW_DESKTOP_ERROR busy" => {
            return Err("工作区正在使用，请切回已有的 TGW 桌面窗口。".into())
        }
        "TGW_DESKTOP_ERROR settings" => {
            return Err("请将 TGW_DESKTOP_HOME 设为绝对路径，端口设为 1 至 65535。".into())
        }
        _ => {}
    }
    let port = line
        .strip_prefix("TGW_DESKTOP_READY http://127.0.0.1:")
        .and_then(|s| {
            s.parse::<u16>()
                .ok()
                .filter(|p| *p > 0 && s == p.to_string())
        })
        .ok_or("网关未就绪，请检查工作区写入权限和 TGW 日志。")?;
    Url::parse(&format!("http://127.0.0.1:{port}/")).map_err(|_| "本机地址无效".into())
}

fn allowed(base: &Url, url: &Url) -> bool {
    url.scheme() == "http"
        && url.origin() == base.origin()
        && url.username().is_empty()
        && url.password().is_none()
}

fn show_dashboard(app: &AppHandle, base: Url) -> tauri::Result<()> {
    let popup_app = app.clone();
    let popup_base = base.clone();
    let (width, height) = app.primary_monitor()?.map_or((1280., 840.), |display| {
        let available = display
            .work_area()
            .size
            .to_logical::<f64>(display.scale_factor());
        (available.width.min(1280.), available.height.min(840.))
    });
    WebviewWindowBuilder::new(app, "main", WebviewUrl::External(base.clone()))
        .title("TGW Desktop")
        .inner_size(width, height)
        .min_inner_size(720., 520.)
        .center()
        .disable_drag_drop_handler()
        .on_navigation(move |url| allowed(&base, url))
        .on_new_window(move |url, _| {
            if allowed(&popup_base, &url) {
                if let Some(win) = popup_app.get_webview_window("main") {
                    let _ = win.navigate(url);
                }
            }
            NewWindowResponse::Deny
        })
        .build()?;
    Ok(())
}

fn start(app: &AppHandle) -> Result<(), String> {
    // Tauri externalBin 在开发模式与安装包中均与主程序同级。绝不从 PATH 启动。
    let exe = std::env::current_exe()
        .map_err(|_| "无法确定安装位置")?
        .with_file_name(format!(
            "tgw-desktop-gateway{}",
            std::env::consts::EXE_SUFFIX
        ));
    let mut cmd = Command::new(&exe);
    cmd.arg("--desktop")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x08000000); // CREATE_NO_WINDOW
    }
    let mut child = cmd
        .spawn()
        .map_err(|_| "无法启动随包网关，请检查应用文件是否完整。")?;
    let state = app.state::<Gateway>();
    *state.input.lock().unwrap() = child.stdin.take();
    let out = child.stdout.take().ok_or("无法读取启动结果")?;
    let (send, recv) = mpsc::channel();
    std::thread::spawn(move || {
        let mut line = String::new();
        if BufReader::new(out).take(256).read_line(&mut line).is_ok() {
            let _ = send.send(line);
        }
    });
    let (done, finished) = mpsc::channel();
    *state.finished.lock().unwrap() = Some(finished);
    let monitor = app.clone();
    let line = recv.recv_timeout(Duration::from_secs(60));
    let url = line
        .map_err(|_| "网关启动超时，请核对工作区和端口。".to_string())
        .and_then(|line| {
            let line = line.strip_suffix('\n').ok_or("网关启动信息不完整")?;
            startup(line.trim_end_matches('\r'))
        });
    let ready = url.is_ok();
    std::thread::spawn(move || {
        let _ = child.wait();
        let _ = done.send(());
        if ready && !monitor.state::<Gateway>().closing.load(Ordering::SeqCst) {
            fail(
                &monitor,
                "本机网关已停止。请重新打开 TGW，任务将按恢复规则处理。".into(),
            );
        }
    });
    show_dashboard(app, url?).map_err(|_| "无法打开看板，请检查系统 WebView 运行库。".into())
}

fn fail(app: &AppHandle, message: String) {
    let handle = app.clone();
    let state = app.state::<Gateway>();
    if state.closing.swap(true, Ordering::SeqCst) {
        return;
    }
    state.input.lock().unwrap().take();
    if let Some(win) = app.get_webview_window("main") {
        let _ = win.hide();
    }
    app.dialog()
        .message(message)
        .title("TGW Desktop")
        .kind(MessageDialogKind::Error)
        .show(move |_| handle.exit(1));
}

fn close_prompt(app: &AppHandle) {
    let state = app.state::<Gateway>();
    if state.prompting.swap(true, Ordering::SeqCst) {
        return;
    }
    let handle = app.clone();
    let buttons =
        MessageDialogButtons::YesNoCancelCustom("最小化".into(), "退出网关".into(), "取消".into());
    let prompt = "最小化可让网关和任务继续运行。退出会停止本机网关，运行中的任务将在下次启动时按恢复规则处理。";
    app.dialog()
        .message(prompt)
        .title("关闭 TGW Desktop")
        .buttons(buttons)
        .show_with_result(move |answer| {
            let state = handle.state::<Gateway>();
            state.prompting.store(false, Ordering::SeqCst);
            let label = match answer {
                MessageDialogResult::Yes => "最小化".into(),
                MessageDialogResult::No => "退出网关".into(),
                MessageDialogResult::Custom(s) => s,
                _ => return,
            };
            if label == "最小化" {
                if let Some(w) = handle.get_webview_window("main") {
                    let _ = w.minimize();
                }
            } else if label == "退出网关" {
                state.closing.store(true, Ordering::SeqCst);
                if let Some(w) = handle.get_webview_window("main") {
                    let _ = w.close();
                }
                handle.exit(0);
            }
        });
}

fn focus_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
    }
}

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _, _| {
            focus_main(app)
        }))
        .plugin(tauri_plugin_dialog::init())
        .plugin(
            tauri_plugin_window_state::Builder::default()
                .with_state_flags(StateFlags::SIZE | StateFlags::POSITION | StateFlags::MAXIMIZED)
                .build(),
        )
        .manage(Gateway::default())
        .setup(|app| {
            let handle = app.handle().clone();
            // 创建 WebView 和等待网关都不能阻塞 Windows 的事件循环。
            std::thread::spawn(move || {
                if let Err(e) = start(&handle) {
                    fail(&handle, e)
                }
            });
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("无法初始化 TGW 桌面窗口")
        .run(|app, event| {
            let state = app.state::<Gateway>();
            match event {
                #[cfg(target_os = "macos")]
                RunEvent::Reopen { .. } => focus_main(app),
                RunEvent::WindowEvent {
                    event: tauri::WindowEvent::CloseRequested { api, .. },
                    ..
                } if !state.closing.load(Ordering::SeqCst) => {
                    api.prevent_close();
                    close_prompt(app);
                }
                RunEvent::ExitRequested { api, .. }
                    if !state.closing.load(Ordering::SeqCst)
                        && app.get_webview_window("main").is_some() =>
                {
                    api.prevent_exit();
                    close_prompt(app);
                }
                RunEvent::Exit => {
                    state.closing.store(true, Ordering::SeqCst);
                    state.input.lock().unwrap().take();
                    if let Some(done) = state.finished.lock().unwrap().take() {
                        let _ = done.recv_timeout(Duration::from_secs(15));
                    }
                }
                _ => {}
            }
        });
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn accepts_only_gateway_origin() {
        let base = startup("TGW_DESKTOP_READY http://127.0.0.1:8788").unwrap();
        assert!(allowed(&base, &base.join("/tasks/7?tab=files").unwrap()));
        for addr in [
            "http://127.0.0.1:1000",
            "https://127.0.0.1:8788",
            "http://user@127.0.0.1:8788",
            "file:///tmp/a",
            "https://example.com",
        ] {
            assert!(!allowed(&base, &Url::parse(addr).unwrap()));
        }
        for addr in [
            "http://localhost:8788",
            "http://127.0.0.1:0",
            "http://127.0.0.1:1234/path",
            "http://127.0.0.1:65536",
        ] {
            assert!(startup(&format!("TGW_DESKTOP_READY {addr}")).is_err());
        }
    }
}
