import 'package:duanju_app/home_screen.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/playback_diagnostics.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'library_feature_fixtures.dart';
import 'player_fixtures.dart';

void main() {
  Future<LocalStore> createStore() async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    await store.setSource('huangju');
    addTearDown(store.dispose);
    return store;
  }

  Future<void> pumpHome(WidgetTester tester, LocalStore store) async {
    tester.view.physicalSize = const Size(390, 844);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        home: HomeScreen(
          repository: LibraryFeatureRepository(),
          store: store,
          initialTab: 1,
          feedPlayerFactory: feedPlayerFactoryForTest,
          feedVideoBuilder: feedVideoBuilderForTest,
        ),
      ),
    );
    await tester.pumpAndSettle();
  }

  testWidgets('three-dot menu hides 提交日志 when upload is not configured', (
    tester,
  ) async {
    debugLogUploadEnabled = null;
    addTearDown(() => debugLogUploadEnabled = null);
    final store = await createStore();
    await pumpHome(tester, store);
    await tester.tap(find.byType(PopupMenuButton<String>));
    await tester.pumpAndSettle();
    expect(find.text('提交日志'), findsNothing);
    expect(find.text('设置与备份'), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('three-dot menu shows 提交日志 and opens the confirmation dialog', (
    tester,
  ) async {
    debugLogUploadEnabled = true;
    addTearDown(() => debugLogUploadEnabled = null);
    final store = await createStore();
    await pumpHome(tester, store);
    await tester.tap(find.byType(PopupMenuButton<String>));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('submit-logs')), findsOneWidget);
    // 位于「设置与备份」之后、「关于」之前。
    final menuTexts = tester
        .widgetList<PopupMenuItem<String>>(find.byType(PopupMenuItem<String>))
        .map((item) => (item.child as Text).data)
        .toList();
    expect(
      menuTexts.indexOf('提交日志'),
      menuTexts.indexOf('设置与备份') + 1,
    );
    await tester.tap(find.byKey(const ValueKey('submit-logs')));
    await tester.pumpAndSettle();
    expect(find.textContaining('最近 10 分钟'), findsOneWidget);
    expect(find.text('取消'), findsOneWidget);
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.textContaining('最近 10 分钟'), findsNothing);
    await tester.pumpWidget(const SizedBox.shrink());
  });
}
