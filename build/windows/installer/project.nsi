Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them with the values from ProjectInfo.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
##
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\bin\app-arm64.exe
####
## The following information is taken from the ProjectInfo file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "MyProject" # Default "{{.Name}}"
## !define INFO_COMPANYNAME    "MyCompany" # Default "{{.Info.CompanyName}}"
## !define INFO_PRODUCTNAME    "MyProduct" # Default "{{.Info.ProductName}}"
## !define INFO_PRODUCTVERSION "1.0.0"     # Default "{{.Info.ProductVersion}}"
## !define INFO_COPYRIGHT      "Copyright" # Default "{{.Info.Copyright}}"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
####
## Include the wails tools
####
!include "wails_tools.nsh"
!include "kub_oscheck.nsh"

# The version information for this two must consist of 4 parts
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!insertmacro MUI_UNPAGE_INSTFILES # Uinstalling page

!insertmacro MUI_LANGUAGE "Russian" # Set the Language of the installer

## The following two statements can be used to sign the installer and the uninstaller. The path to the binaries are provided in %1
#!uninstfinalize 'signtool --file "%1"'
#!finalize 'signtool --file "%1"'

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe" # Name of the installer's file.
InstallDir "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}" # Default installing folder ($PROGRAMFILES is Program Files folder).
ShowInstDetails show # This will always show the installation details.

## KUB Connect in proxy mode points the WinINet system proxy at
## socks=127.0.0.1:<port>. taskkill /F skips the app's cleanup, so the proxy
## would stay aimed at a dead port (ERR_PROXY_CONNECTION_FAILED). Run right
## after the app is killed: any such value is stale by then.
## Note: an elevated installer under a different admin account sees that
## account's HKCU; the app's own startup cleanup covers that case.
!macro kub.resetStaleProxy
    ReadRegStr $1 HKCU "Software\Microsoft\Windows\CurrentVersion\Internet Settings" "ProxyServer"
    StrCpy $2 $1 16
    ${If} $2 == "socks=127.0.0.1:"
        WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Internet Settings" "ProxyEnable" 0
        ; Give back the PAC script the app set aside (sysproxy_windows.go).
        ReadRegStr $1 HKCU "Software\Microsoft\Windows\CurrentVersion\Internet Settings" "KUBConnectSavedAutoConfigURL"
        ${If} $1 != ""
            WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Internet Settings" "AutoConfigURL" $1
            DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Internet Settings" "KUBConnectSavedAutoConfigURL"
        ${EndIf}
        System::Call 'wininet::InternetSetOptionW(p 0, i 39, p 0, i 0)'
        System::Call 'wininet::InternetSetOptionW(p 0, i 37, p 0, i 0)'
    ${EndIf}
!macroend

Function .onInit
   !insertmacro kub.checkWindows

   ; Detect existing installation and offer upgrade
   SetRegView 64
   ReadRegStr $0 HKLM "${UNINST_KEY}" "DisplayVersion"
   ${If} $0 != ""
      MessageBox MB_YESNO|MB_ICONQUESTION \
         "KUB Connect $0 уже установлен.$\nОбновить до ${INFO_PRODUCTVERSION}?" \
         IDYES do_upgrade IDNO do_abort
      do_abort:
         Abort
      do_upgrade:
         ExecWait 'taskkill /F /IM "${PRODUCT_EXECUTABLE}" /T'
         !insertmacro kub.resetStaleProxy
   ${EndIf}
FunctionEnd

Section
    !insertmacro wails.setShellContext

    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR

    !insertmacro wails.files

    ; Wintun driver DLL for TUN mode. Installed beside the exe (admin-only
    ; directory) so the elevated app never loads it from a user-writable cache.
    File "/oname=wintun.dll" "..\..\..\internal\wintundll\wintun_amd64.dll"

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols

    !insertmacro wails.writeUninstaller
SectionEnd

Section "uninstall"
    !insertmacro wails.setShellContext

    # Stop a running instance (it would also lock files under $INSTDIR) and
    # undo the system proxy it may leave behind.
    ExecWait 'taskkill /F /IM "${PRODUCT_EXECUTABLE}" /T'
    !insertmacro kub.resetStaleProxy
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "KUB Connect" # internal/autostart

    RMDir /r "$AppData\${PRODUCT_EXECUTABLE}" # Remove the WebView2 DataPath

    RMDir /r $INSTDIR

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    # Offer to remove user data (config, geo cache, wintun driver).
    # Kept by default so a reinstall preserves servers/settings.
    MessageBox MB_YESNO|MB_ICONQUESTION \
        "Удалить настройки и данные KUB Connect?$\n(сервера, настройки, geo-базы)" \
        IDYES uninst_purge IDNO uninst_keep
    uninst_purge:
        # The app writes config under the per-user profile (Go os.UserConfigDir →
        # %AppData%\kub-connect). The uninstaller runs elevated, where the wails
        # macro sets shell context to "all" so $AppData would resolve to
        # C:\ProgramData and miss the user's data entirely. Force current-user
        # context here so $AppData/$LocalAppData point at the real locations.
        SetShellVarContext current
        RMDir /r "$AppData\${INFO_PROJECTNAME}"      # %AppData%\kub-connect — state.json
        RMDir /r "$LocalAppData\${INFO_PROJECTNAME}" # %LocalAppData%\kub-connect — geo + wintun.dll
        !insertmacro wails.setShellContext           # restore context for the rest of the section
    uninst_keep:

    !insertmacro wails.deleteUninstaller
SectionEnd
