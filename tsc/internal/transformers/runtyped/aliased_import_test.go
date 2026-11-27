package runtyped_test

import (
	"testing"
)

// TestAliasedImportReceiveType checks that a call to a function with a
// ReceiveType parameter gets its type argument passed directly when the
// function is imported under another name. The import must be resolved by the
// name the module exports it under, not by its local alias: with the alias,
// `import { assert as assertType } from '@runtyped/type'` resolved to the
// unrelated assertType export, which has no ReceiveType parameter, and the call
// was emitted as `assertType(1)` with no type at all.
func TestAliasedImportReceiveType(t *testing.T) {
	t.Parallel()

	// assertType and isType mirror @runtyped/type's exports of the same names:
	// they take a Type, not a ReceiveType.
	const lib = "export function assert<T>(data: unknown, type?: ReceiveType<T>): void {}\n" +
		"export function assertType(data: unknown, type: unknown): void {}\n" +
		"export function isType(data: unknown, type: unknown): boolean { return true; }\n"
	const libDTS = "export declare function assert<T>(data: unknown, type?: ReceiveType<T>): void;\n" +
		"export declare function assertType(data: unknown, type: unknown): void;\n" +
		"export declare function isType(data: unknown, type: unknown): boolean;\n"
	const defaultLib = "export default function receive<T>(type?: ReceiveType<T>) {}\n"
	const user = "interface User { id: number }\n"

	cases := []struct {
		name   string
		files  map[string]string
		callee string // the local name the call is emitted with
		args   string // the value arguments before the injected type
	}{
		{
			name:   "AliasCollidesWithExportWithoutReceiveType",
			files:  map[string]string{"lib.ts": lib, "app.ts": "import { assert as assertType } from './lib';\n" + user + "assertType<User>(1);\n"},
			callee: "assertType", args: "1, ",
		},
		{
			name:   "AliasCollidesWithOtherExport",
			files:  map[string]string{"lib.ts": lib, "app.ts": "import { assert as isType } from './lib';\n" + user + "isType<User>(1);\n"},
			callee: "isType", args: "1, ",
		},
		{
			name:   "AliasCollidesInDTS",
			files:  map[string]string{"lib.d.ts": libDTS, "app.ts": "import { assert as assertType } from './lib';\n" + user + "assertType<User>(1);\n"},
			callee: "assertType", args: "1, ",
		},
		{
			name: "AliasCollidesInPackage",
			files: map[string]string{
				"node_modules/@repro/type/package.json": `{"name":"@repro/type","types":"index.d.ts"}`,
				"node_modules/@repro/type/index.d.ts":   libDTS,
				"app.ts":                                "import { assert as assertType } from '@repro/type';\n" + user + "assertType<User>(1);\n",
			},
			callee: "assertType", args: "1, ",
		},
		{
			name:   "AliasCollidesWithNothing",
			files:  map[string]string{"lib.ts": lib, "app.ts": "import { assert as myAssert } from './lib';\n" + user + "myAssert<User>(1);\n"},
			callee: "myAssert", args: "1, ",
		},
		{
			name: "ReExportAlias",
			files: map[string]string{
				"lib.ts":   lib,
				"index.ts": "export { assert as check } from './lib';\n",
				"app.ts":   "import { check } from './index';\n" + user + "check<User>(1);\n",
			},
			callee: "check", args: "1, ",
		},
		{
			name: "ReExportAliasCollidesWithExport",
			files: map[string]string{
				"lib.ts":   lib,
				"index.ts": "export { assert as isType } from './lib';\n",
				"app.ts":   "import { isType } from './index';\n" + user + "isType<User>(1);\n",
			},
			callee: "isType", args: "1, ",
		},
		{
			name: "AliasedImportOfReExportAlias",
			files: map[string]string{
				"lib.ts":   lib,
				"index.ts": "export { assert as check } from './lib';\n",
				"app.ts":   "import { check as assertType } from './index';\n" + user + "assertType<User>(1);\n",
			},
			callee: "assertType", args: "1, ",
		},
		{
			name: "LocalReExportOfAliasedImport",
			files: map[string]string{
				"lib.ts":   lib,
				"index.ts": "import { assert as isType } from './lib';\nexport { isType as check };\n",
				"app.ts":   "import { check } from './index';\n" + user + "check<User>(1);\n",
			},
			callee: "check", args: "1, ",
		},
		{
			name:   "DefaultImportOfDefaultFunction",
			files:  map[string]string{"lib.ts": defaultLib, "app.ts": "import receive from './lib';\n" + user + "receive<User>();\n"},
			callee: "receive", args: "",
		},
		{
			name: "DefaultImportOfExportAssignment",
			files: map[string]string{
				"lib.ts": "function receive<T>(type?: ReceiveType<T>) {}\nexport default receive;\n",
				"app.ts": "import r from './lib';\n" + user + "r<User>();\n",
			},
			callee: "r", args: "",
		},
		{
			name: "ReExportDefaultAlias",
			files: map[string]string{
				"lib.ts":   defaultLib,
				"index.ts": "export { default as receive } from './lib';\n",
				"app.ts":   "import { receive } from './index';\n" + user + "receive<User>();\n",
			},
			callee: "receive", args: "",
		},
		{
			name: "LocalReExportOfDefaultImport",
			files: map[string]string{
				"lib.ts":   defaultLib,
				"index.ts": "import r from './lib';\nexport { r as receive };\n",
				"app.ts":   "import { receive } from './index';\n" + user + "receive<User>();\n",
			},
			callee: "receive", args: "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			appJS := compileFilesJS(t, c.files)["/app.js"]
			t.Logf("app.js:\n%s", appJS)
			// The type is passed directly, as the ReceiveType argument...
			assertContains(t, appJS, c.callee+"("+c.args+"(__ΩΩ0 || (__ΩΩ0 = [() => __ΩUser, \"n!\"])))")
			// ...not through the Ω side channel, and is never dropped.
			assertNotContains(t, appJS, c.callee+".Ω =")
			assertNotContains(t, appJS, c.callee+"("+c.args+");")
		})
	}

	// `export *` does not re-export a default export, so a default import
	// through it must not resolve to the inner module's default function: the
	// call gets the Ω fallback rather than an argument it may not take.
	t.Run("ExportStarSkipsDefault", func(t *testing.T) {
		t.Parallel()
		appJS := compileFilesJS(t, map[string]string{
			"lib.ts":   defaultLib,
			"index.ts": "export * from './lib';\n",
			"app.ts":   "import receive from './index';\n" + user + "receive<User>();\n",
		})["/app.js"]
		t.Logf("app.js:\n%s", appJS)
		assertContains(t, appJS, "receive.Ω =")
		assertNotContains(t, appJS, "receive((__ΩΩ0")
	})
}
