; SPDX-License-Identifier: Apache-2.0
; Silent uninstall and upgrades always leave the independent service running.
!macro NSIS_HOOK_PREUNINSTALL
  ${IfNot} ${Silent}
  ${AndIf} $PassiveMode <> 1
  ${AndIf} $UpdateMode <> 1
    ReadRegStr $0 HKLM "SYSTEM\CurrentControlSet\Services\ownsand-agent" "ImagePath"
    ${If} $0 != ""
      MessageBox MB_YESNO|MB_DEFBUTTON2|MB_ICONQUESTION "OwnSand will keep running after you remove Lino. Do you also want to review removing OwnSand?" IDNO lino_keep_service
      ExecWait '"$INSTDIR\${MAINBINARYNAME}.exe" --review-ownsand-removal' $1
      ${If} $1 != 0
        MessageBox MB_OK "OwnSand was not removed. You can remove it later with the OwnSand installer."
      ${EndIf}
      lino_keep_service:
    ${EndIf}
  ${EndIf}
!macroend
