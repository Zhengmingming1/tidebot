package webui

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestCapabilityReimportUI: an installed bundle extension whose files are
// missing gets a Re-import button that opens the existing file picker (no
// native dialog); the picker resets so the same file can be chosen again; the
// two refusals the server still has are shown in the owner's language.
func TestCapabilityReimportUI(t *testing.T) {
	src := strings.ReplaceAll(liveSrc(t), "\r\n", "\n")
	for _, want := range []string{
		`'<button type="button" class="btn sm primary" data-cap-reimport data-tip="' + esc(T("cap.reimport_tip")) + '">' + esc(T("cap.reimport")) + '</button>'`,
		`$$("[data-cap-reimport]", results).forEach(function (b) { b.addEventListener("click", function () { var input = $("#cap-import"); if (input) input.click(); }); });`,
		`var file = e.target.files[0]; e.target.value = ""; capImportFile(file).catch(capImportFail);`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("capabilities.js lacks %q", want)
		}
	}
	fn := regexpFunc(t, src, "  function capImportFail(e) {")
	if regexpNative.MatchString(fn) {
		t.Error("import errors must not use native dialogs")
	}
	for _, lang := range []string{"zh-CN", "en"} {
		raw, err := os.ReadFile("static/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"cap.reimport", "cap.reimport_tip", "cap.import_err_already_installed", "cap.import_err_same_version", "cap.files_missing_import_tip", "mw.cap_import"} {
			if strings.TrimSpace(m[k]) == "" {
				t.Errorf("%s missing %s", lang, k)
			}
		}
		if strings.Contains(m["cap.files_missing_import_tip"], "卸载") || strings.Contains(strings.ToLower(m["cap.files_missing_import_tip"]), "uninstall") {
			t.Errorf("%s tip still says to uninstall", lang)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := fn + `
const assert = require("node:assert/strict");
const state = {dict:{"cap.import_err_same_version":1,"cap.import_err_already_installed":1}};
const toasts = [], failed = [];
function T(k){return "T:"+k;}
function toast(m, bad){toasts.push([m, bad]);}
function fail(e){failed.push(e);}
capImportFail({data:{code:"same_version"}, message:"this bundle is the version already installed"});
capImportFail({data:{code:"already_installed"}, message:"x"});
const other = {data:{code:"invalid_bundle"}, message:"bundle file hash mismatch"};
capImportFail(other);
capImportFail(new Error("offline"));
assert.deepEqual(toasts, [["T:cap.import_err_same_version", true], ["T:cap.import_err_already_installed", true]]);
assert.equal(failed.length, 2);
assert.equal(failed[0], other);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("capImportFail: %v\n%s", err, out)
	}
	// An older server answers plugins.list with null when there are none: the
	// Installed tab must stay clean instead of printing a TypeError.
	inv := regexpFunc(t, src, "  function capLoadLegacyInventory(root) {") + `
const assert = require("node:assert/strict");
const appended = [];
const root = {appendChild(x){appended.push(x);}, insertAdjacentHTML(){appended.push("html");}};
const document = {contains(){return true;}, createElement(){return {};}};
function rpc(){return Promise.resolve(null);}
function esc(s){return s;} function T(k){return k;}
capLoadLegacyInventory(root);
setTimeout(()=>{assert.deepEqual(appended, []);}, 10);
`
	if out, err := exec.Command(node, "-e", inv).CombinedOutput(); err != nil {
		t.Fatalf("capLoadLegacyInventory(null): %v\n%s", err, out)
	}
}
