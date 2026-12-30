package io.hopaxis.mobile;

import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ActivityInfo;
import android.content.pm.PackageManager;
import android.os.Build;
import java.io.File;
import java.util.EnumSet;
import javax.xml.parsers.DocumentBuilderFactory;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.shadow.api.Shadow;
import org.robolectric.annotation.Config;
import org.robolectric.shadows.ShadowPackageManager;
import org.w3c.dom.Element;
import org.w3c.dom.NodeList;
import static org.junit.Assert.*;
import io.hopaxis.mobile.IconPalette.Icon;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = {28, 35}, manifest = Config.NONE)
public class LauncherRuntimeTest {

    @Test public void componentTransitionsAndInterruptedUpdate() throws Exception {
        Context app = RuntimeEnvironment.getApplication();
        String pkg = app.getPackageName();
        PackageManager pm = app.getPackageManager();
        ShadowPackageManager actual = Shadow.extract(pm);
        NodeList aliases = DocumentBuilderFactory.newInstance().newDocumentBuilder()
                .parse(new File(System.getProperty("hopaxis.manifest"))).getElementsByTagName("activity-alias");
        assertEquals(8, aliases.getLength());
        EnumSet<Icon> names = EnumSet.noneOf(Icon.class);
        for (int i = 0; i < aliases.getLength(); i++) {
            Element el = (Element)aliases.item(i);
            String alias = "io.hopaxis.mobile" + el.getAttribute("android:name");
            ActivityInfo a = new ActivityInfo();
            a.packageName = pkg;
            a.applicationInfo = app.getApplicationInfo();
            a.name = alias;
            a.targetActivity = el.getAttribute("android:targetActivity");
            assertEquals("io.hopaxis.mobile.PanelActivity", a.targetActivity);
            a.enabled = Boolean.parseBoolean(el.getAttribute("android:enabled"));
            a.exported = true;
            for (Icon icon : Icon.values()) if (alias.equals(icon.alias)) {
                assertTrue(names.add(icon));
                assertEquals(icon == Icon.DEFAULT, a.enabled);
            }
            actual.addOrUpdateActivity(a);
            IntentFilter filter = new IntentFilter(Intent.ACTION_MAIN);
            filter.addCategory(Intent.CATEGORY_LAUNCHER);
            actual.addIntentFilterForActivity(new ComponentName(pkg,alias),filter);
        }
        assertEquals(EnumSet.allOf(Icon.class), names);
        LauncherIcons icons = new LauncherIcons(app);
        assertTrue(icons.supported());
        assertTrue(icons.following());
        icons.follow(false);
        assertFalse(new LauncherIcons(app).following());
        assertEquals(Icon.DEFAULT, icons.current());
        icons.follow(true);
        assertTrue(new LauncherIcons(app).following());
        for (Icon icon : Icon.values()) {
            assertTrue(icons.select(icon));
            assertEquals(icon, icons.current());
            assertTrue(icons.select(icon));
            assertEquals(icon, new LauncherIcons(app).current());
            for (Icon candidate : Icon.values()) {
                ComponentName component = new ComponentName(pkg,candidate.alias);
                int state = pm.getComponentEnabledSetting(component);
                assertEquals(icon==candidate, state==PackageManager.COMPONENT_ENABLED_STATE_ENABLED ||
                    (state==PackageManager.COMPONENT_ENABLED_STATE_DEFAULT&&candidate==Icon.DEFAULT));
                if (state!=PackageManager.COMPONENT_ENABLED_STATE_DEFAULT)
                    assertEquals(PackageManager.DONT_KILL_APP, actual.getComponentEnabledSettingFlags(component));
            }
        }
        // Death on API 28-32 can leave the new and old launchers temporarily
        // enabled. Restart the production selector from its persisted intent.
        app.getSharedPreferences("launcher",Context.MODE_PRIVATE).edit()
            .putString("transition",Icon.IRIS.name()).commit();
        pm.setComponentEnabledSetting(new ComponentName(pkg,Icon.IRIS.alias),
            PackageManager.COMPONENT_ENABLED_STATE_ENABLED,PackageManager.DONT_KILL_APP);
        LauncherIcons resumed=new LauncherIcons(app);
        assertEquals(Icon.IRIS,resumed.current());
        resumed.follow(false);
        assertFalse(new LauncherIcons(app).following());
        assertTrue(resumed.select(Icon.DEFAULT));
        assertEquals(Icon.DEFAULT,new LauncherIcons(app).current());
        System.out.println("PASS Android API "+Build.VERSION.SDK_INT+" all launchers and interrupted transition recovery");
    }
}
