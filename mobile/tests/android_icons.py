#!/usr/bin/env python3
"""Run Android launcher integration on the JVM with Robolectric's Apache-licensed AOSP builds."""
import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

root = Path(__file__).resolve().parent
app = root.parent/"android/src/main"
platforms = {
    "9-robolectric-4913185-2-i7":"24687b9ea919eb20f5e27e47274f2aa711e98eb332d4769d34044a3b4952a71393831d0a3f61ba726dc8fe220673a76138c11a0716f304999e5b029146fe88eb",
    "15-robolectric-12650502-i7":"87bdd0341838f5f630e1ff412ab29cb2f06e0f8cb7751f14679d11b4ee6084873001f8f6a8581ae6e139fa7c9a654b632412827430f984ebecc3c2588674f7e7",
}


def run(*cmd,**kw):
    subprocess.run(cmd,check=True,**kw)


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache",type=Path,required=True)
    parser.add_argument("--mvn",default="mvn")
    parser.add_argument("--offline",action="store_true")
    parser.add_argument("--portal",action="store_true",help="include unsigned production classes and subscription alarm tests")
    args=parser.parse_args()
    cache=args.cache.resolve()
    jars=cache/"libs"
    sdk=cache/"platforms"
    sdk.mkdir(parents=True,exist_ok=True)
    if not args.offline:
        run(args.mvn,"-B","-C","--no-transfer-progress","-Dmaven.repo.local="+str(cache/"repo"),"-f",root/"icons/pom.xml",
            "org.apache.maven.plugins:maven-dependency-plugin:3.8.1:copy-dependencies","-DoutputDirectory="+str(jars))
    for version,digest in platforms.items():
        name=f"android-all-instrumented-{version}.jar"
        path=sdk/name
        if not args.offline and not path.exists():
            url=f"https://repo.maven.apache.org/maven2/org/robolectric/android-all-instrumented/{version}/{name}"
            run("curl","--proto","=https","-fsSL","--max-time","360",url,"-o",path)
        assert hashlib.sha512(path.read_bytes()).hexdigest()==digest,version
    with tempfile.TemporaryDirectory(prefix="hopaxis-icon-") as scratch:
        work=Path(scratch)
        for aar in jars.glob("*.aar"):
            with zipfile.ZipFile(aar) as archive:
                (work/(aar.stem+".jar")).write_bytes(archive.read("classes.jar"))
        cp=os.pathsep.join(map(str,[work,work/"*",jars/"*",sdk/("android-all-instrumented-"+list(platforms)[-1]+".jar")]))
        files=app/"java/io/hopaxis/mobile"
        stubs=Path(os.environ["HOPAXIS_ANDROID_CACHE"])/"android.jar"
        tests=["io.hopaxis.mobile.LauncherRuntimeTest"]
        sources=[files/"Controller.java",files/"IconPalette.java",files/"LauncherIcons.java"]
        if args.portal:
            sys.path.insert(0,str(root.parent/"android"))
            import build
            scratch_app=work/"app"
            scratch_app.mkdir()
            build.build(scratch_app,stubs.parent,output=scratch_app,offline=True)
            cp=os.pathsep.join((cp,str(scratch_app/"classes")))
            tests.append("io.hopaxis.mobile.PortalRuntimeTest")
            sources=[root/"icons/PortalRuntimeTest.java"]
        compile_cp=os.pathsep.join((str(stubs),cp))
        run("javac","--release","17","-encoding","UTF-8","-d",work,"-cp",compile_cp,
            *sources,root/"icons/LauncherRuntimeTest.java")
        run("java","-ea","-Xmx1500m","-Drobolectric.offline=true","-Drobolectric.dependency.dir="+str(sdk),
            "-Dhopaxis.manifest="+str(app/"AndroidManifest.xml"),"-cp",cp,"org.junit.runner.JUnitCore",
            *tests,cwd=work)


if __name__=="__main__":
    main()
