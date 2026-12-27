<div align="center">

<img src="web/icon-192.png" width="96" height="96" alt="W-Feature">

# W-Feature

**WIPI 에뮬레이터**

KTF · LGT · SKT 피처폰 게임 지원

[![Release](https://img.shields.io/github/v/release/movingwoo/wfeature?style=flat-square)](https://github.com/movingwoo/wfeature/releases)
[![License](https://img.shields.io/badge/license-MIT-blue?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/movingwoo/wfeature?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/platform-Windows%20%C2%B7%20macOS%20%C2%B7%20Linux%20%C2%B7%20Android%20%C2%B7%20iOS-555?style=flat-square)](#시작하기)

**[다운로드](https://github.com/movingwoo/wfeature/releases) · [시작하기](#시작하기) · [사용법](#사용법) · [문서](docs/README.md) · [변경 내역](CHANGELOG.md)**

</div>

> [!WARNING]
> 개발 중인 에뮬레이터입니다. 일부 게임은 실행되지 않거나 도중에 멈출 수 있습니다.
> 문제 제보 시 사용한 버전과 기기, 문제가 생긴 장면과 재현 순서를 알려 주세요.
> 가능하면 세이브 파일과 디버그 빌드에서 저장한 로그도 첨부해 주세요.

## 특징

- KTF·LGT·SKT 게임 실행
- 퀵세이브·퀵로드, 게임 세이브 백업과 복구
- 키보드·게임패드·가상 키패드 지원
- 화질 개선 필터, 전체화면, 배속 조절 기능
- 게임 메모리 변조 치트 기능
- 개인 서버, [공유 서버](#공유-서버-운영) 지원

## 시작하기

[Releases](https://github.com/movingwoo/wfeature/releases)에서 운영체제와 CPU에 맞는 파일을 다운로드합니다.

| 운영체제 | 파일 이름 끝부분 | 실행 | 처음 한 번 |
|---|---|---|---|
| Windows | `windows-amd64.zip` | `start.bat` 더블 클릭 | SmartScreen에서 **추가 정보**를 누른 뒤 **실행** 선택 |
| macOS | Apple Silicon은 `darwin-arm64.tar.gz`, Intel은 `darwin-amd64.tar.gz` | `start.command` 더블 클릭 | 실행이 차단되면 Control 키를 누른 채 클릭하고 **열기** 선택 |
| Linux | x86-64는 `linux-amd64.tar.gz`, ARM64는 `linux-arm64.tar.gz` | `./start.sh` | 실행 권한이 없으면 `chmod +x start.sh stop.sh status.sh update.sh wfeature-server` |
| Android | `android-arm64.apk` | APK 설치 | 출처를 알 수 없는 앱 허용 |
| iOS | `ios-arm64.ipa` | IPA 사이드로드 | AltStore·Sideloadly로 본인 Apple ID 서명 |

### PC 버전 업데이트

서버를 종료하고 진행합니다.

- **0.7.0 이하에서 처음 업데이트할 때**는 [Releases](https://github.com/movingwoo/wfeature/releases)에서 운영체제와 CPU에 맞는 새 배포본을 받아 압축을 풉니다. **서버 실행 파일**(`wfeature-server` 또는 `wfeature-server.exe`)과 **업데이트 파일**(`update.bat`, `update.command` 또는 `update.sh`)을 기존 설치 폴더에 복사합니다.
- 그 이상 버전은 설치 폴더에서 Windows는 `update.bat`, macOS는 `update.command`, Linux는 `./update.sh`를 실행합니다. 

### 게임 추가와 실행

1. **＋ 게임 추가**를 눌러 `.zip` 또는 `.jar` 파일을 선택합니다. PC에서는 `games/ktf/`처럼 `games/` 바로 아래의 폴더에 파일을 직접 넣어도 됩니다.
2. 게임 이름을 눌러 목록을 엽니다. 이름이나 한글 초성을 입력해 검색할 수 있습니다.
3. 게임을 선택하고 **실행**을 누릅니다. 화면이 잘리면 **설정**에서 **📱 화면** 크기를 바꾼 뒤 **지금 재시작**을 선택합니다.

<img src="docs/images/main.webp" width="300" alt="게임 선택 화면의 실행 버튼과 세이브·설정 백업 메뉴">

### PC 서버에 접속하기

PC에서 기본적으로 `http://127.0.0.1:11541`로 접근합니다.  
같은 네트워크의 휴대폰에서는 HTTPS 주소(`https://<PC IP>:11641`)를 사용합니다.  
처음 접속할 때 서버가 만든 사설 인증서에 대한 경고가 표시될 수 있습니다.

개인 모드에서는 서버에 접속 가능한 모두가 게임과 세이브를 사용할 수 있습니다.  
운영체제별 실행과 종료 방법과 명령어는 압축 파일 안의 `README.txt`를 확인합니다.

직접 소스로 실행하려면 Go 1.26 이상이 필요합니다.  
[빌드와 실행 방법](docs/running.md#the-local-server)을 참고하세요.

## 사용법

<details>
<summary><b>키보드</b></summary>

<br>

| 키보드 | 전화기 키 |
|---|---|
| 방향키 | 위 / 아래 / 왼쪽 / 오른쪽 |
| Space | 가운데(확인) |
| Backspace | 취소 (CLR) |
| \ | 통화 |
| M | 메뉴 (왼쪽 위 소프트키) |
| , | 우상단 (오른쪽 위 소프트키) |
| 1 2 3 | 1 2 3 |
| Q W E | 4 5 6 |
| A S D | 7 8 9 |
| Z X C | \* 0 # |

키보드에서 키를 한 번 누르면 **설정**에 **⌨️ 키보드 매핑 변경**이 나타납니다.  
바꿀 키 이름을 선택하고 새 키를 누르세요.

<img src="docs/images/keyboard-mapping.webp" width="300" alt="키보드 매핑 변경">

</details>

<details>
<summary><b>게임패드</b></summary>

<br>

게임패드를 연결한 뒤 아무 버튼이나 한 번 누르면 연결됩니다.  
기본 배치는 다음과 같습니다.

| 게임패드 | 전화기 키 |
|---|---|
| 십자키 / 왼스틱 | 위 / 아래 / 왼쪽 / 오른쪽 |
| 오른스틱 | 숫자 1~9 — 5를 둘러싼 8방향 (↖ 1, ↑ 2, ↗ 3, ← 4, → 6, ↙ 7, ↓ 8, ↘ 9) |
| A / B | 가운데(확인) / 취소 (CLR) |
| X / Y | 5 / 0 |
| LB / RB | 메뉴 / 우상단 |
| LT / RT | \* / # |
| View / Menu | 통화 / 설정 열기·닫기 |
| L3 / R3 | 연사 전환 / 전체화면 |

**설정**의 **🕹️ 게임패드 매핑 변경**에서 각 버튼에 원하는 키를 배정할 수 있습니다.

<img src="docs/images/gamepad-mapping.webp" width="300" alt="게임패드 매핑 변경">

</details>

<details>
<summary><b>설정</b></summary>

<br>

키패드의 빨간 `설정` 키를 누릅니다.

**음량**과 **조작** 옆에서 **전체**(기본값) 또는 **이 게임만**을 각각 선택합니다.
**조작**은 키패드 타입과 배치, 키보드·게임패드 매핑에 적용됩니다.

- **🎵 배경음 / 🔊 효과음** — 음량
- **🎬 사운드 싱크** — 소리가 빠르거나 느린 경우 싱크 조정
- **🔍 화질** — 원본 / hq2x / hq3x / hq4x
- **📱 화면** — 게임별 단말기 화면 크기 선택 (기본값 **자동**)
- **🎮 키패드 타입 / 세부 조정** — 키패드 배치를 고르거나 편집
- **⛶ 전체화면** — 게임 화면 전체 확대
- **📳 진동** — 진동 여부
- **⏩ 속도** — 0.25배~4배
- **🎯 치트** — 게임 메모리 값 찾기·고정
- **🔤 문자 입력** — 게임에서 선택한 입력 칸에 키보드로 글자 입력
- **🔄 재시작** — 현재 게임을 종료하고 게임 선택 화면으로 돌아가기

<img src="docs/images/settings.webp" width="300" alt="음량은 이 게임만, 조작은 전체로 선택한 설정 패널">

</details>

<details>
<summary><b>한글과 문자 입력</b></summary>

<br>

1. 게임에서 이름을 적을 칸을 선택하고 **설정**의 **🔤 문자 입력**을 엽니다.
2. **입력 가능**이 표시되면 휴대폰이나 PC 키보드로 글자를 입력합니다.
3. **입력**을 눌러 게임에 반영합니다. **삽입**이 표시되는 칸에서는 게임의 현재 커서 위치에 글자가 들어갑니다.

</details>

<details>
<summary><b>가상 키패드 편집</b></summary>

<br>

**설정**의 **🎮 키패드 세부 조정**에서 14열×9행 격자에 키를 배치합니다.

1. 버튼이나 빈칸을 누르고 넣을 키를 고릅니다.
2. 버튼을 크게 만들려면 **여러 칸 선택**으로 서로 붙은 칸을 고르고 **합치기**를 누릅니다.
3. **완료**를 눌러 편집을 마칩니다.

<img src="docs/images/keypad-mapping.webp" width="300" alt="키패드 세부 조정">

</details>

<details>
<summary><b>퀵세이브와 퀵로드</b></summary>

<br>

키패드에서 **퀵세이브**를 누르면 현재 플레이 상태를 저장합니다.  
**퀵로드**를 누르면 그 시점으로 돌아갑니다.  
게임 안에서 저장한 파일은 그대로 유지됩니다.

**게임 선택 화면**과 플레이 중 **설정**에서 마지막 퀵세이브의 화면과 저장 시각을 확인할 수 있습니다.  
서버를 다시 시작한 뒤에는 게임을 고르고 **퀵세이브로 시작**을 누르세요.

</details>

<details>
<summary><b>세이브와 설정 백업</b></summary>

<br>

게임 선택 화면의 **백업**에서 **내보내기**와 **가져오기**를 사용할 수 있습니다.

| 파일 | 담기는 내용 |
|---|---|
| 게임 세이브 데이터 (`.wfs`) | 선택한 게임 안에서 저장한 진행 기록. 퀵세이브와 미리보기는 제외 |
| 에뮬레이터 설정 (`.json`) | 현재 브라우저에 저장된 전체 및 게임별 조작·음량 설정, 게임별 화면 크기·속도 등 |

**세이브**의 기본 저장 위치는 PC 배포판에서는 실행 파일 옆 `savedata/`, 소스에서 실행한 서버에서는 `var/savedata/`입니다.  
세이브를 가져올 때는 덮어쓰거나 삭제할 파일을 확인하세요.  
직전 세이브로 되돌리려면 같은 게임에서 **복구본 받기**로 내려받은 파일을 다시 가져옵니다.

**설정**은 브라우저와 접속 주소별로 저장됩니다.  
다른 기기나 주소로 옮길 때는 설정 파일도 따로 백업해야 합니다.  
게임 별 설정은 게임 목록에서 폴더와 파일 이름이 같아야 적용됩니다.

</details>

<details>
<summary><b>치트</b></summary>

<br>

1. 바꾸려는 값을 치트 패널에 넣고 **이 값으로 찾기**를 누릅니다.
2. 게임에서 값을 바꾼 뒤 새 값으로 다시 찾습니다. 후보가 줄어들 때까지 반복합니다.
3. 원하는 주소 옆의 **고정**을 누릅니다. **고정된 값**에서 숫자를 바꾸거나 **해제**를 눌러 고정을 풀 수 있습니다.

<img src="docs/images/cheat.webp" width="300" alt="치트 패널">

</details>

## 공유 서버 운영

압축을 푼 폴더에서 서버를 시작할 때마다 `-multi` 옵션을 붙입니다.  
Windows 명령 프롬프트에서는 `start.bat -multi`, macOS에서는 `./start.command -multi`, Linux에서는 `./start.sh -multi`를 사용합니다.

- 운영자가 `games/`에 넣은 게임을 모든 이용자가 확인할 수 있습니다. 게임 추가와 삭제는 운영자가 직접 수행합니다.
- HTTPS 주소로 접속해 계정을 만듭니다. 일반 세이브와 퀵세이브는 계정별로 저장합니다.
- 계정당 한 게임을 실행할 수 있습니다. 연결이 끊겨도 서버가 실행 중이면 5분 안에 같은 계정으로 다시 접속해 이어 할 수 있습니다.

외부에 공개할 때는 인증 프록시 등으로 계정 생성과 게임 연결(WebSocket)을 포함한 사이트 전체의 접근을 제한해야 합니다.  
[공유 서버 설정과 백업 방법](docs/running.md#shared-hosting)을 참고하세요.

## 라이선스

W-Feature는 [MIT 라이선스](LICENSE)를 따릅니다.  
함께 배포하는 구성 요소별 라이선스 전문은 [`THIRD-PARTY-NOTICES.md`](internal/licenses/THIRD-PARTY-NOTICES.md)와 배포판에 포함되어 있습니다.

| 구성 요소 | 쓰임 | 라이선스 |
|---|---|---|
| `golang.org/x/text`, `golang.org/x/image` | Go 모듈, 정적 링크 | BSD-3-Clause |
| `modernc.org/sqlite` | 계정 데이터베이스용 Go 드라이버와 SQLite 변환 코드 | BSD-3-Clause |
| SQLite | 계정 데이터베이스 엔진 | 퍼블릭 도메인 |
| `modernc.org/libc` | SQLite 변환 코드의 C 런타임 | BSD-3-Clause, MIT 등 |
| `modernc.org/mathutil` | C 런타임의 정수 연산 | BSD-3-Clause |
| `modernc.org/memory` | C 런타임의 메모리 할당과 매핑 | BSD-3-Clause |
| `github.com/dustin/go-humanize` | C 런타임 진단용 숫자 서식 | MIT |
| `github.com/google/uuid` | C 런타임의 UUID 처리 | BSD-3-Clause |
| `github.com/mattn/go-isatty` | C 런타임의 터미널 감지 | MIT |
| `github.com/ncruces/go-strftime` | C 런타임의 시간 서식 | MIT |
| `github.com/remyoudompheng/bigfft` | 큰 정수 곱셈 | BSD-3-Clause |
| `golang.org/x/sys` | Go 모듈, 데스크톱 서버에 정적 링크 | BSD-3-Clause |
| NeoDGM (Neo둥근모) | 임베드 폰트 | SIL OFL 1.1 (Reserved Font Name) |
| Galmuri9 | 임베드 폰트 | SIL OFL 1.1 (Reserved Font Name) |
| hqx | `internal/filter/hqx`와 `web/hqx-patterns.js`의 결정 테이블 번역본 | MIT OR Apache-2.0 |

## 후원

프로젝트가 마음에 드셨다면 [GitHub Sponsors](https://github.com/sponsors/movingwoo)로 후원하실 수 있습니다.  
후원 여부와 관계없이 모든 기능은 동일하게 제공됩니다.
