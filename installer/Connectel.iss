#ifndef AppVersion
  #error AppVersion must be supplied with /DAppVersion=x.y.z
#endif

[Setup]
AppId={{6FCAD8A6-56B5-4975-8A90-4D87695482D8}
AppName=Connectel
AppVersion={#AppVersion}
AppPublisher=Connectel
AppPublisherURL=https://github.com/tonicontrerasreina-wq/connectel
AppSupportURL=https://github.com/tonicontrerasreina-wq/connectel/issues
DefaultDirName={localappdata}\Connectel
DefaultGroupName=Connectel
DisableDirPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.22000
OutputDir=..\installer-out
OutputBaseFilename=ConnectelSetup
SetupIconFile=..\connectel.ico
UninstallDisplayIcon={app}\Connectel.exe
Compression=lzma2
SolidCompression=yes
CloseApplications=yes
RestartApplications=no
UsePreviousAppDir=yes
WizardStyle=modern

[Languages]
Name: "spanish"; MessagesFile: "compiler:Languages\Spanish.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Crear acceso directo en el escritorio"; GroupDescription: "Accesos directos:"; Flags: checkedonce

[Files]
Source: "..\release\Connectel.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\Connectel"; Filename: "{app}\Connectel.exe"; WorkingDir: "{app}"; AppUserModelID: "Connectel.Desktop"
Name: "{autodesktop}\Connectel"; Filename: "{app}\Connectel.exe"; WorkingDir: "{app}"; AppUserModelID: "Connectel.Desktop"; Tasks: desktopicon

[Run]
Filename: "{app}\Connectel.exe"; Description: "Abrir Connectel"; Flags: nowait postinstall skipifsilent
